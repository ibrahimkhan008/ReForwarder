<script setup lang="ts">
import { ref, computed, onMounted, nextTick, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { authApi } from '../../api/auth'
import { oauthApi } from '../../api/oauth'
import { webauthnApi, passkeysSupported, serializeAssertion, type SerializedCredential } from '../../api/webauthn'
import { useAuthStore } from '../../stores/auth'
import { useNotificationStore } from '../../stores/notification'
import AuthLayout from './AuthLayout.vue'
import type { OAuthProviderInfo } from '../../api/types'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const notification = useNotificationStore()

const email = ref('')
const password = ref('')
const twoFactorCode = ref('')
const loading = ref(false)
const requires2FA = ref(false)
const registrationEnabled = ref(false)
const passwordResetEnabled = ref(false)
const oauthProviders = ref<OAuthProviderInfo[]>([])
const ssoAvailable = ref(false)
const ssoMode = ref(false)
const loginError = ref(router.currentRoute.value.query.error as string || '')
const emailError = ref('')
const passwordError = ref('')
const codeError = ref('')
const showPassword = ref(false)

// R-19 passkey sign-in: offered whenever the browser can run WebAuthn. A
// passkey that verifies but still owes the TOTP factor parks its pending
// token here; the 2FA step then finishes the passkey login with the code.
const passkeysHere = computed(() => passkeysSupported())
const passkeyLoading = ref(false)
const passkeyPendingToken = ref('')

const emailInput = ref<HTMLInputElement | null>(null)
const codeInput = ref<HTMLInputElement | null>(null)

// Surface a Caps Lock warning while typing the password — a common cause of
// "invalid credentials" on the first try.
const capsOn = ref(false)
function onCaps(e: KeyboardEvent) {
  capsOn.value = e.getModifierState?.('CapsLock') ?? false
}

const heading = computed(() => {
  if (requires2FA.value) return 'Two-factor authentication'
  return ssoMode.value ? 'Continue with SSO' : 'Sign in to your account'
})
const subheading = computed(() => {
  if (requires2FA.value) {
    return passkeyPendingToken.value
      ? 'Your passkey was verified — enter your two-factor code to finish.'
      : 'Enter the code from your authenticator app.'
  }
  return ssoMode.value ? "We'll redirect you to your identity provider." : undefined
})

onMounted(async () => {
  emailInput.value?.focus()
  try {
    const [regRes, oauthRes] = await Promise.all([
      authApi.registrationStatus(),
      oauthApi.providers(),
    ])
    registrationEnabled.value = regRes.data.data.registration_enabled
    passwordResetEnabled.value = regRes.data.data.password_reset_enabled
    oauthProviders.value = oauthRes.data.data.providers || []
    ssoAvailable.value = !!oauthRes.data.data.sso_available
  } catch { /* ignore */ }
})


watch(requires2FA, (on) => {
  if (on) nextTick(() => codeInput.value?.focus())
})

// R-10: the same field accepts a single-use recovery code (letters + dash)
// when the authenticator is lost. Pure digit input stays TOTP-shaped —
// truncated to 6 and auto-submitted on the sixth digit — while input carrying
// letters is left untouched for the user to submit manually.
watch(twoFactorCode, (val) => {
  codeError.value = ''
  if (!/^\d+$/.test(val)) return
  const digits = val.slice(0, 6)
  if (digits !== val) {
    twoFactorCode.value = digits
    return
  }
  if (digits.length === 6 && !loading.value) handleLogin()
})

function oauthLogin(slug: string) {
  // Full page navigation to the backend OAuth authorize endpoint
  window.location.href = `/api/v1/auth/oauth/${slug}/authorize`
}

const ssoChecking = ref(false)
function enterSSOMode() {
  ssoMode.value = true
  password.value = ''
}
function exitSSOMode() {
  ssoMode.value = false
}
async function submitSSO() {
  emailError.value = ''
  if (!email.value) {
    emailError.value = 'Enter your email to continue.'
    return
  }
  ssoChecking.value = true
  try {
    const res = await oauthApi.discoverSSO(email.value)
    const slug = res.data.data?.slug
    if (slug) {
      oauthLogin(slug)
      return
    }
    notification.info('No SSO configured for this email.')
  } catch (err: any) {
    if (err?.response?.status === 404) {
      notification.info('No SSO configured for this email.')
    } else {
      notification.error('SSO lookup failed.')
    }
  } finally {
    ssoChecking.value = false
  }
}

async function handleLogin() {
  emailError.value = ''
  passwordError.value = ''
  codeError.value = ''
  if (requires2FA.value) {
    if (!twoFactorCode.value) {
      codeError.value = 'Enter the code from your authenticator app, or a recovery code.'
      return
    }
  } else {
    if (!email.value) emailError.value = 'Enter your email address.'
    if (!password.value) passwordError.value = 'Enter your password.'
    if (emailError.value || passwordError.value) return
  }
  loading.value = true
  try {
    if (requires2FA.value && passkeyPendingToken.value) {
      // Second factor for an already-verified passkey: finish the passkey
      // login with the pending token instead of replaying the password.
      await auth.passkeyLogin({
        email: email.value.trim(),
        pending_token: passkeyPendingToken.value,
        two_factor_code: twoFactorCode.value,
      })
    } else {
      await auth.login(email.value, password.value, requires2FA.value ? twoFactorCode.value : undefined)
    }
    goAfterLogin()
  } catch (err: any) {
    if (err?.requires2FA) {
      requires2FA.value = true
      notification.info('Please enter your two-factor authentication code.')
      return
    }
    // GAP-12: the two_factor_required policy demands enrollment before this
    // account may proceed. The session is live; land the user on the 2FA
    // setup card.
    if (err?.requires2FASetup) {
      notification.info('Two-factor authentication must be set up before you can continue.')
      router.push({ path: '/profile', query: { setup: '2fa' } })
      return
    }
    // Check for 2FA required response (401 with requires_2fa flag)
    if (err?.response?.status === 401 && err?.response?.data?.data?.requires_2fa) {
      requires2FA.value = true
      notification.info('Please enter your two-factor authentication code.')
      return
    }
    if (err?.response?.status === 429) {
      notification.error('Too many login attempts. Please try again later.')
      return
    }
    const message = err?.response?.data?.error?.message || err?.response?.data?.error || err?.message || 'Login failed.'
    notification.error(message)
  } finally {
    loading.value = false
  }
}

function goAfterLogin() {
  const redirect = route.query.redirect
  const target = typeof redirect === 'string' && redirect.startsWith('/') ? redirect : '/'
  router.push(target)
}

// R-19 passkey sign-in: begin → browser ceremony → finish, which issues the
// same session as a password login. A 401 with requires_2fa means the passkey
// verified but the account owes the TOTP factor — the pending token parks the
// context so the code step finishes the same login.
async function handlePasskeyLogin() {
  emailError.value = ''
  if (!email.value.trim()) {
    emailError.value = 'Enter your email address.'
    return
  }
  passkeyLoading.value = true
  try {
    const begin = await webauthnApi.beginLogin(email.value.trim())
    const options = begin.data.data as unknown as PublicKeyCredentialRequestOptions
    const credential = await navigator.credentials.get({ publicKey: options })
    if (!credential) throw new Error('No passkey credential was returned')
    await finishPasskeyLogin(serializeAssertion(credential as PublicKeyCredential))
  } catch (err: any) {
    if (err?.name === 'NotAllowedError') {
      notification.error('Passkey sign-in was cancelled or timed out.')
    } else if (err?.name === 'InvalidStateError') {
      notification.error('No passkey for this account is available on this device.')
    } else {
      const message = err?.response?.data?.error?.message || err?.message || 'Passkey sign-in failed.'
      notification.error(message)
    }
  } finally {
    passkeyLoading.value = false
  }
}

async function finishPasskeyLogin(assertion: SerializedCredential) {
  try {
    await auth.passkeyLogin({ email: email.value.trim(), assertion })
    goAfterLogin()
  } catch (err: any) {
    if (err?.requires2FASetup) {
      // GAP-12: the account owes its forced 2FA enrollment.
      notification.info('Two-factor authentication must be set up before you can continue.')
      router.push({ path: '/profile', query: { setup: '2fa' } })
      return
    }
    if (err?.response?.status === 401 && err?.response?.data?.data?.requires_2fa) {
      passkeyPendingToken.value = err.response.data.data.pending_token || ''
      requires2FA.value = true
      twoFactorCode.value = ''
      notification.info('Passkey verified — enter your two-factor code to finish.')
      return
    }
    throw err
  }
}

function resetLogin() {
  requires2FA.value = false
  twoFactorCode.value = ''
  passkeyPendingToken.value = ''
}
</script>

<template>
  <AuthLayout :title="heading" :subtitle="subheading">
    <!-- Error surfaced via redirect (OAuth failure, session revoked, etc.) -->
    <div v-if="loginError" class="auth-alert" role="alert">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/></svg>
      <span>{{ loginError.replace(/_/g, ' ') }}</span>
    </div>

    <form class="auth-form" @submit.prevent="ssoMode ? submitSSO() : handleLogin()">
      <template v-if="!requires2FA">
        <div class="form-group">
          <label class="form-label" for="email">Email</label>
          <input
            id="email"
            ref="emailInput"
            v-model="email"
            type="email"
            class="form-input"
            :class="{ 'form-input-error': emailError }"
            placeholder="you@example.com"
            autocomplete="email"
            :disabled="loading || ssoChecking"
            :aria-invalid="!!emailError"
            :aria-describedby="emailError ? 'email-error' : undefined"
            @input="emailError = ''"
          />
          <small v-if="emailError" id="email-error" class="form-error">{{ emailError }}</small>
        </div>
        <div v-if="!ssoMode" class="form-group">
          <div class="form-label-row">
            <label class="form-label" for="password">Password</label>
            <router-link v-if="passwordResetEnabled" class="forgot-link" :to="{ name: 'forgot-password' }">
              Forgot password?
            </router-link>
          </div>
          <div class="password-wrap">
            <input
              id="password"
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              class="form-input"
              :class="{ 'form-input-error': passwordError }"
              placeholder="Enter your password"
              autocomplete="current-password"
              :disabled="loading"
              :aria-invalid="!!passwordError"
              :aria-describedby="passwordError ? 'password-error' : undefined"
              @input="passwordError = ''"
              @keyup="onCaps"
              @keydown="onCaps"
            />
            <button
              type="button"
              class="password-toggle"
              :aria-label="showPassword ? 'Hide password' : 'Show password'"
              :title="showPassword ? 'Hide password' : 'Show password'"
              @click="showPassword = !showPassword"
            >
              <svg v-if="showPassword" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17.94 17.94A10.07 10.07 0 0112 20c-7 0-11-8-11-8a18.45 18.45 0 015.06-5.94M9.9 4.24A9.12 9.12 0 0112 4c7 0 11 8 11 8a18.5 18.5 0 01-2.16 3.19m-6.72-1.07a3 3 0 11-4.24-4.24"/><line x1="1" y1="1" x2="23" y2="23"/></svg>
              <svg v-else width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>
            </button>
          </div>
          <small v-if="passwordError" id="password-error" class="form-error">{{ passwordError }}</small>
          <Transition name="fade">
            <p v-if="capsOn" class="caps-hint">
              <span class="mdi mdi-apple-keyboard-caps"><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><use href="#chevron-up" width="24" height="24"></use></svg></span> Caps Lock is on
            </p>
          </Transition>
        </div>
      </template>
      <template v-else>
        <div class="form-group">
          <label class="form-label" for="2fa-code">Authentication code</label>
          <input
            id="2fa-code"
            ref="codeInput"
            v-model="twoFactorCode"
            type="text"
            class="form-input totp-input"
            :class="{ 'form-input-error': codeError }"
            placeholder="000000"
            maxlength="12"
            autocomplete="one-time-code"
            :disabled="loading"
            :aria-invalid="!!codeError"
            :aria-describedby="codeError ? 'code-error' : undefined"
          />
          <small v-if="codeError" id="code-error" class="form-error">{{ codeError }}</small>
          <small class="form-hint">Lost your authenticator? One of your recovery codes works here too.</small>
        </div>
      </template>
      <button v-if="!ssoMode" type="submit" class="btn btn-primary auth-btn" :disabled="loading">
        <span v-if="loading" class="spinner"></span>
        {{ loading ? 'Signing in...' : 'Sign in' }}
      </button>
      <button v-if="ssoMode" type="submit" class="btn btn-primary auth-btn" :disabled="ssoChecking">
        <span v-if="ssoChecking" class="spinner"></span>
        {{ ssoChecking ? 'Checking...' : 'Continue' }}
      </button>
      <!-- R-19 passkey sign-in: offered whenever the browser supports WebAuthn.
           The email scopes the ceremony to the account's credentials. -->
      <button
        v-if="passkeysHere && !ssoMode"
        type="button"
        class="btn btn-secondary auth-btn"
        style="margin-top: 8px"
        :disabled="loading || passkeyLoading"
        @click="handlePasskeyLogin"
      >
        <span v-if="passkeyLoading" class="spinner"></span>
        {{ passkeyLoading ? 'Waiting for your passkey…' : 'Sign in with a passkey' }}
      </button>
      <button v-if="!requires2FA && !ssoMode && ssoAvailable" type="button" class="btn btn-secondary auth-btn" style="margin-top: 8px" @click="enterSSOMode">
        Continue with SSO
      </button>
      <button v-if="ssoMode" type="button" class="btn btn-secondary auth-btn" style="margin-top: 8px" @click="exitSSOMode">
        Back to password sign in
      </button>
      <button v-if="requires2FA" type="button" class="btn btn-secondary auth-btn" style="margin-top: 8px" @click="resetLogin">
        Back to Login
      </button>
    </form>

    <!-- OAuth Providers -->
    <div v-if="oauthProviders.length > 0 && !requires2FA && !ssoMode" class="oauth-section">
      <div class="oauth-divider">
        <span>or</span>
      </div>
      <div class="oauth-buttons">
        <button
          v-for="p in oauthProviders"
          :key="p.slug"
          class="btn btn-secondary auth-btn oauth-btn"
          @click="oauthLogin(p.slug)"
        >
          <svg v-if="p.type === 'google'" width="18" height="18" viewBox="0 0 24 24"><path d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92a5.06 5.06 0 01-2.2 3.32v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.1z" fill="#4285F4"/><path d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z" fill="#34A853"/><path d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18A10.97 10.97 0 001 12c0 1.77.42 3.45 1.18 4.93l3.66-2.84z" fill="#FBBC05"/><path d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z" fill="#EA4335"/></svg>
          <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0110 0v4"/></svg>
          Sign in with {{ p.name }}
        </button>
      </div>
    </div>

    <div class="auth-footer">
      <template v-if="registrationEnabled">
        <span>Don't have an account?</span>
        <router-link to="/register">Sign up</router-link>
      </template>
      <span v-else>Contact your administrator for an account.</span>
    </div>
  </AuthLayout>
</template>

<style scoped>
.form-label-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
}
.forgot-link {
  font-size: 12px;
  font-weight: 500;
  color: var(--accent);
}

.password-wrap { position: relative; }
.password-wrap .form-input { padding-right: 40px; }
.password-toggle {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: 36px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  color: var(--text-muted);
  cursor: pointer;
}
.password-toggle:hover { color: var(--text-primary); }

.form-input-error { border-color: var(--danger-500); }
.form-input-error:focus { border-color: var(--danger-500); }

.form-error {
  display: block;
  font-size: 12px;
  color: var(--danger-text);
  margin-top: 6px;
}

.form-hint {
  display: block;
  font-size: 12px;
  color: var(--text-muted);
  margin-top: 6px;
}

.auth-form { margin-top: 4px; }

.caps-hint {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 6px 0 0;
  font-size: 12px;
  color: var(--warning-text);
}
.caps-hint .mdi { font-size: 15px; }

.fade-enter-active,
.fade-leave-active { transition: opacity 150ms ease; }
.fade-enter-from,
.fade-leave-to { opacity: 0; }

.auth-btn {
  width: 100%;
  padding: 11px 18px;
  font-size: 15px;
  margin-top: 4px;
}

.totp-input {
  font-size: 24px;
  text-align: center;
  letter-spacing: 8px;
  font-family: var(--font-mono);
  font-variant-numeric: tabular-nums;
}

.auth-footer {
  text-align: center;
  margin-top: 22px;
  font-size: 14px;
  color: var(--text-muted);
  display: flex;
  gap: 6px;
  justify-content: center;
}
.auth-footer a { color: var(--accent); font-weight: 500; }

.oauth-section { margin-top: 18px; }

.oauth-divider {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}
.oauth-divider::before, .oauth-divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--border-primary);
}
.oauth-divider span {
  font-size: 12px;
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: 0.05em;
}

.oauth-buttons { display: flex; flex-direction: column; gap: 8px; }

.oauth-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  font-weight: 500;
}

.auth-alert {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 16px;
  padding: 10px 12px;
  font-size: 13px;
  color: var(--danger-text);
  background: var(--danger-50);
  border: 1px solid color-mix(in srgb, var(--danger-500) 30%, transparent);
  border-radius: var(--radius);
  text-transform: capitalize;
}
.auth-alert svg { flex-shrink: 0; }
</style>
