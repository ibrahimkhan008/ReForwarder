<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { smtpRelayApi } from '../../api/smtpRelay'
import type { SMTPCredential, SMTPCredentialCreateInput, SMTPCredentialCreateResponse } from '../../api/types'
import { infoApi, type AppInfo } from '../../api/info'
import { useNotificationStore } from '../../stores/notification'
import { useConfirm } from '../../composables/useConfirm'
import { useModalSafeClose } from '../../composables/useModalSafeClose'
import { apiMessage } from '../../composables/apiError'
import { useWorkspaceStore } from '../../stores/workspace'
import { usePagination } from '@/composables/usePagination'
import Pagination from '../../components/Pagination.vue'

const notify = useNotificationStore()
const wsStore = useWorkspaceStore()
const { confirm } = useConfirm()

// Credential usernames are technical identifiers: 3–64 chars of lowercase
// letters, digits and . _ - separators, starting with a letter or digit.
const USERNAME_RE = /^[a-z0-9][a-z0-9._-]{2,63}$/

// Hostname overrides mirror the backend rule: 1–253 chars of letters, digits
// and . _ - separators, starting and ending with a letter or digit. Case
// is tolerated on input (the server lowercases); single labels are valid.
const HOSTNAME_RE = /^[a-z0-9](?:[a-z0-9._-]{0,251}[a-z0-9])?$/i

// Limited-scope allowlist entries use the same backend-shaped hostname rule.
// Free text — entries are NOT checked against the workspace's verified domains.
const ALLOWED_DOMAIN_RE = /^[a-z0-9](?:[a-z0-9._-]{0,251}[a-z0-9])?$/i

const credentials = ref<SMTPCredential[]>([])
const loading = ref(true)
const featureDisabled = ref(false)
const appInfo = ref<AppInfo | null>(null)

const showCreateModal = ref(false)
const newCredentialName = ref('')
const newCredentialIPs = ref('')
const creating = ref(false)
const newConnectionType = ref<'internal' | 'public'>('internal')
const newDomainScope = ref<'multiple' | 'limited'>('multiple')
const newAllowedDomainsText = ref('')
const newUsername = ref('')
const newHostname = ref('')

const createdCredential = ref<SMTPCredentialCreateResponse | null>(null)
const showCredentialModal = ref(false)
const copied = ref(false)

const showEditModal = ref(false)
const editing = ref<SMTPCredential | null>(null)
const editForm = ref({ name: '', username: '' })
const editHostname = ref('')
const saving = ref(false)

// Limited-scope allowlist: free text split on commas and newlines, trimmed,
// lowercased, empties dropped. Entries are sent as typed (the server
// re-normalizes and dedupes); they never need to be workspace-verified.
const newAllowedDomainsList = computed(() =>
  newAllowedDomainsText.value
    .split(/[,\n]/)
    .map(d => d.trim().toLowerCase())
    .filter(d => d.length > 0)
)
// Inline error mirrors the username/hostname idiom: it appears when the user
// typed something that fails validation, not while the field is pristine.
const newAllowedDomainsInvalid = computed(
  () =>
    newDomainScope.value === 'limited' &&
    (newAllowedDomainsList.value.some(d => !ALLOWED_DOMAIN_RE.test(d)) ||
      (newAllowedDomainsText.value.trim() !== '' && newAllowedDomainsList.value.length === 0))
)
// The Public entry point only exists when the operator configured a public SMTP
// hostname; the server would refuse it with 400 otherwise.
const publicRelayAvailable = computed(() => !!appInfo.value?.features?.relay_public_available)
const newUsernameInvalid = computed(() => newUsername.value.trim() !== '' && !USERNAME_RE.test(newUsername.value.trim()))
const editUsernameInvalid = computed(() => editForm.value.username.trim() !== '' && !USERNAME_RE.test(editForm.value.username.trim()))
// The hostname is sent as typed, so validation runs on the raw value: any
// whitespace or stray character fails the backend-shaped regex.
const newHostnameInvalid = computed(() => newHostname.value !== '' && !HOSTNAME_RE.test(newHostname.value))
const editHostnameInvalid = computed(() => editHostname.value !== '' && !HOSTNAME_RE.test(editHostname.value))

const { pageable, goToPage } = usePagination(async (page) => {
  loading.value = true
  try {
    const res = await smtpRelayApi.list(page, pageable.value.size)
    credentials.value = res.data.data
    pageable.value = res.data.pageable
    featureDisabled.value = false
  } catch (e: any) {
    if (e?.response?.status === 404) {
      featureDisabled.value = true
    } else {
      console.error('Failed to load SMTP credentials', e)
    }
  } finally {
    loading.value = false
  }
})

// The domain scope and connection type only matter at create time; the
// limited-scope allowlist is plain text, so no lookups are needed on open.
function openCreateModal() {
  showCreateModal.value = true
  newConnectionType.value = 'internal'
  newHostname.value = ''
  newAllowedDomainsText.value = ''
}

async function createCredential() {
  if (!newCredentialName.value.trim()) return
  if (newUsernameInvalid.value) return
  if (newHostnameInvalid.value) return
  if (newDomainScope.value === 'limited' && (newAllowedDomainsList.value.length === 0 || newAllowedDomainsInvalid.value)) return
  creating.value = true
  try {
    const allowedIPs = newCredentialIPs.value
      .split(/[,\n]/)
      .map(ip => ip.trim())
      .filter(ip => ip.length > 0)
    const payload: SMTPCredentialCreateInput = { name: newCredentialName.value.trim() }
    if (newUsername.value.trim()) payload.username = newUsername.value.trim()
    if (allowedIPs.length > 0) payload.allowed_ips = allowedIPs
    payload.domain_scope = newDomainScope.value
    payload.connection_type = newConnectionType.value
    // Limited scope carries the free-text allowlist; the server verifies
    // nothing here — it only normalizes and validates each hostname.
    if (newDomainScope.value === 'limited') payload.allowed_domains = newAllowedDomainsList.value
    // Send the hostname only when non-empty — empty means auto, and
    // smtpRelay.ts omits the key for empties (presence semantics).
    if (newHostname.value) payload.hostname = newHostname.value
    const res = await smtpRelayApi.create(payload)
    createdCredential.value = res.data.data
    showCreateModal.value = false
    newCredentialName.value = ''
    newUsername.value = ''
    newHostname.value = ''
    newCredentialIPs.value = ''
    newConnectionType.value = 'internal'
    newDomainScope.value = 'multiple'
    newAllowedDomainsText.value = ''
    showCredentialModal.value = true
    notify.success('SMTP credential created')
    await goToPage(pageable.value.current_page)
  } catch (e) {
    notify.error(apiMessage(e, 'Failed to create SMTP credential'))
  } finally {
    creating.value = false
  }
}

function openEditModal(cred: SMTPCredential) {
  editing.value = cred
  editForm.value = { name: cred.name, username: cred.username }
  // Older list payloads may not carry hostname at all — treat that as auto.
  editHostname.value = cred.hostname ?? ''
  showEditModal.value = true
}

async function updateCredential() {
  if (!editing.value) return
  if (!editForm.value.name.trim() || !editForm.value.username.trim()) return
  if (editUsernameInvalid.value) return
  if (editHostnameInvalid.value) return
  saving.value = true
  try {
    // The hostname key always goes out: empty string is the explicit
    // reset-to-auto, a value overrides it (pointer semantics).
    await smtpRelayApi.update(editing.value.id, {
      name: editForm.value.name.trim(),
      username: editForm.value.username.trim(),
      hostname: editHostname.value,
    })
    notify.success('SMTP credential updated')
    showEditModal.value = false
    editing.value = null
    await goToPage(pageable.value.current_page)
  } catch (e) {
    notify.error(apiMessage(e, 'Failed to update SMTP credential'))
  } finally {
    saving.value = false
  }
}

async function revokeCredential(cred: SMTPCredential) {
  const confirmed = await confirm({
    title: 'Revoke SMTP Credential',
    message: `Are you sure you want to revoke "${cred.name}"? This credential will immediately stop working and cannot be reactivated.`,
    confirmText: 'Revoke',
    variant: 'danger',
  })
  if (!confirmed) return
  try {
    await smtpRelayApi.revoke(cred.id)
    notify.success('SMTP credential revoked')
    await goToPage(pageable.value.current_page)
  } catch {
    notify.error('Failed to revoke SMTP credential')
  }
}

async function deleteCredential(cred: SMTPCredential) {
  const confirmed = await confirm({
    title: 'Delete SMTP Credential',
    message: `Are you sure you want to permanently delete "${cred.name}"? This action cannot be undone.`,
    confirmText: 'Delete',
    variant: 'danger',
  })
  if (!confirmed) return
  try {
    await smtpRelayApi.delete(cred.id)
    notify.success('SMTP credential deleted')
    await goToPage(pageable.value.current_page)
  } catch {
    notify.error('Failed to delete SMTP credential')
  }
}

function copyCredential() {
  if (!createdCredential.value) return
  const c = createdCredential.value
  const text = `Host: ${c.host}\nPort: ${c.port}\nEncryption: ${c.encryption}\nUsername: ${c.username}\nPassword: ${c.password}`
  navigator.clipboard.writeText(text)
  copied.value = true
  setTimeout(() => (copied.value = false), 2000)
}

function closeCredentialModal() {
  showCredentialModal.value = false
  createdCredential.value = null
  copied.value = false
}

function credentialStatus(cred: SMTPCredential): { label: string; class: string } {
  if (cred.revoked) return { label: 'Revoked', class: 'badge-danger' }
  return { label: 'Active', class: 'badge-success' }
}

function formatDate(dateStr: string): string {
  return new Date(dateStr).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}

const { watchClickStart, confirmClickEnd } = useModalSafeClose(() => {
  showCreateModal.value = false
})

const { watchClickStart: watchEditClickStart, confirmClickEnd: confirmEditClickEnd } = useModalSafeClose(() => {
  showEditModal.value = false
})

onMounted(() => {
  infoApi.get().then((res) => { appInfo.value = res.data.data }).catch(() => {})
})
</script>

<template>
  <div>
    <div class="page-header">
      <h1>SMTP Relay</h1>
      <button v-if="wsStore.canEdit && !featureDisabled" class="btn btn-primary" @click="openCreateModal">Create Credential</button>
    </div>

    <div v-if="appInfo?.openapi_docs && !featureDisabled" class="card api-docs-callout">
      <div class="api-docs-text">
        <strong>Developer resources</strong>
        <span>Authenticate an existing SMTP client with these credentials to relay mail through ReForwarder's outbound pipeline.</span>
      </div>
      <div class="api-docs-links">
        <a class="btn btn-secondary btn-sm" href="/docs" target="_blank" rel="noopener noreferrer">API Reference</a>
      </div>
    </div>

    <div v-if="loading" class="loading-page">
      <div class="spinner"></div>
    </div>

    <div v-else-if="featureDisabled" class="card">
      <div class="empty-state">
        <h3>SMTP Relay is disabled</h3>
        <p>
          Ask your administrator to enable it by setting
          <code>POSTA_SMTP_RELAY_ENABLED=true</code> and configuring the SMTP listener.
        </p>
      </div>
    </div>

    <div v-else class="card">
      <div v-if="credentials.length === 0" class="empty-state">
        <h3>No SMTP Credentials</h3>
        <p>Create a credential to let an SMTP client relay mail through ReForwarder.</p>
      </div>

      <template v-else>
        <div class="table-wrapper">
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Username</th>
                <th>Created</th>
                <th>Last Used</th>
                <th>IP Allowlist</th>
                <th>Status</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="cred in credentials" :key="cred.id">
                <td>
                  {{ cred.name }}
                  <small
                    style="font-size: 12px; color: var(--text-muted); display: block; margin-top: 2px"
                  >{{ cred.connection_type === 'public' ? 'Public' : 'Internal' }}</small>
                </td>
                <td>
                  <code>{{ cred.username }}</code>
                  <small
                    v-if="cred.domain_scope === 'single'"
                    style="font-size: 12px; color: var(--text-muted); display: block; margin-top: 2px"
                  >domain: {{ cred.domain }}</small>
                  <small
                    v-else-if="cred.domain_scope === 'limited' && cred.allowed_domains && cred.allowed_domains.length > 0"
                    style="font-size: 12px; color: var(--text-muted); display: block; margin-top: 2px"
                  >domains: {{ cred.allowed_domains.slice(0, 2).join(', ') }}<span v-if="cred.allowed_domains.length > 2"> +{{ cred.allowed_domains.length - 2 }} more</span></small>
                </td>
                <td>{{ formatDate(cred.created_at) }}</td>
                <td>{{ cred.last_used_at ? formatDate(cred.last_used_at) : 'Never' }}</td>
                <td>
                  <template v-if="cred.allowed_ips && cred.allowed_ips.length > 0">
                    <code v-for="(ip, i) in cred.allowed_ips.slice(0, 2)" :key="i" style="margin-right: 4px; font-size: 12px">{{ ip }}</code>
                    <span v-if="cred.allowed_ips.length > 2" style="font-size: 12px; color: var(--text-muted)">+{{ cred.allowed_ips.length - 2 }} more</span>
                  </template>
                  <span v-else style="color: var(--text-muted)">Any</span>
                </td>
                <td>
                  <span class="badge" :class="credentialStatus(cred).class">{{ credentialStatus(cred).label }}</span>
                </td>
                <td>
                  <div style="display: flex; gap: 6px">
                    <button
                      v-if="wsStore.canEdit && !cred.revoked"
                      class="btn btn-secondary btn-sm"
                      @click="openEditModal(cred)"
                    >
                      Edit
                    </button>
                    <button
                      v-if="wsStore.canEdit && !cred.revoked"
                      class="btn btn-warning btn-sm"
                      @click="revokeCredential(cred)"
                    >
                      Revoke
                    </button>
                    <button
                      v-if="wsStore.canEdit && cred.revoked"
                      class="btn btn-danger btn-sm"
                      @click="deleteCredential(cred)"
                    >
                      Delete
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <Pagination :pageable="pageable" @page="goToPage" />
      </template>
    </div>

    <!-- Create Credential Modal -->
    <div v-if="showCreateModal" class="modal-overlay" @mousedown="watchClickStart" @mouseup="confirmClickEnd">
      <div class="modal" @mousedown.stop @mouseup.stop>
        <div class="modal-header">
          <h3>Create SMTP Credential</h3>
        </div>
        <div class="modal-body">
          <div class="form-group">
            <label class="form-label">Connection type</label>
            <div class="cred-conn-cards">
              <label class="cred-conn-card" :class="{ 'cred-conn-card-checked': newConnectionType === 'internal' }">
                <input type="radio" name="conn-type" value="internal" v-model="newConnectionType" />
                <span class="cred-conn-text">
                  <strong>Internal</strong>
                  <small>For private networks, internal services, or Docker networks where internal hostnames resolve.</small>
                </span>
              </label>
              <label
                class="cred-conn-card"
                :class="{
                  'cred-conn-card-checked': newConnectionType === 'public',
                  'cred-conn-card-disabled': !publicRelayAvailable,
                }"
              >
                <input type="radio" name="conn-type" value="public" v-model="newConnectionType" :disabled="!publicRelayAvailable" />
                <span class="cred-conn-text">
                  <strong>Public</strong>
                  <small>For external apps, servers, websites, or mail clients connecting over the Internet.</small>
                </span>
              </label>
            </div>
            <small v-if="!publicRelayAvailable" class="cred-conn-unavailable">Public SMTP endpoint is not configured on this server.</small>
          </div>
          <div class="form-group">
            <label class="form-label">Hostname <span style="font-weight: 400; color: var(--text-muted)">(optional)</span></label>
            <input
              v-model="newHostname"
              class="form-input"
              placeholder="Auto (server hostname for this connection type)"
            />
            <p v-if="newHostnameInvalid" class="form-error">
              Invalid hostname — 1–253 chars: letters, digits, dots, dashes, underscores; must start and end with a letter or digit.
            </p>
            <p v-else class="form-hint">
              Override the hostname shown in your connection settings. Leave empty to use the server hostname for the selected connection type.
            </p>
          </div>
          <div class="form-group">
            <label class="form-label">How many domains do you need email users for?</label>
            <div class="cred-scope-toggle">
              <label class="cred-scope-option">
                <input type="radio" value="multiple" v-model="newDomainScope" />
                <span>Multiple — send as any verified domain of this workspace</span>
              </label>
              <label class="cred-scope-option">
                <input type="radio" value="limited" v-model="newDomainScope" />
                <span>Limited — allow only specific domains</span>
              </label>
            </div>
          </div>
          <div v-if="newDomainScope === 'limited'" class="form-group">
            <label class="form-label">Allowed domains *</label>
            <textarea
              v-model="newAllowedDomainsText"
              class="form-input"
              rows="3"
              placeholder="e.g. mail.customer.com&#10;team-uplink.test"
            ></textarea>
            <p v-if="newAllowedDomainsInvalid" class="form-error">
              Invalid domain — 1–253 chars: letters, digits, dots, dashes, underscores; must start and end with a letter or digit.
            </p>
            <p v-else class="form-hint">
              One or more sender domains, comma or newline separated. These do not need to be verified in the workspace — the credential will only be able to send as these domains.
            </p>
          </div>
          <div class="form-group">
            <label class="form-label">Name</label>
            <input
              v-model="newCredentialName"
              class="form-input"
              placeholder="e.g. Legacy App, Staging"
              @keyup.enter="createCredential"
            />
          </div>
          <div class="form-group">
            <label class="form-label">Username <span style="font-weight: 400; color: var(--text-muted)">(optional)</span></label>
            <input
              v-model="newUsername"
              class="form-input"
              placeholder="Auto-generated if left empty"
            />
            <p v-if="newUsernameInvalid" class="form-error">
              Invalid username — 3–64 chars: lowercase letters, digits, dots, dashes, underscores; must start with a letter or digit.
            </p>
            <p v-else class="form-hint">3–64 chars: lowercase letters, digits, dots, dashes, underscores; must start with a letter or digit</p>
          </div>
          <div class="form-group">
            <label class="form-label">Allowed IPs <span style="font-weight: 400; color: var(--text-muted)">(optional)</span></label>
            <textarea
              v-model="newCredentialIPs"
              class="form-input"
              rows="3"
              placeholder="Comma or newline separated, e.g.&#10;192.168.1.1&#10;10.0.0.0/24"
            ></textarea>
            <small style="font-size: 12px; color: var(--text-muted); margin-top: 4px; display: block">
              Restrict this credential to specific IP addresses. Leave empty to allow all.
            </small>
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn btn-secondary" @click="showCreateModal = false">Cancel</button>
          <button
            class="btn btn-primary"
            :disabled="creating || !newCredentialName.trim() || newHostnameInvalid || (newDomainScope === 'limited' && (newAllowedDomainsList.length === 0 || newAllowedDomainsInvalid))"
            @click="createCredential"
          >
            {{ creating ? 'Creating...' : 'Create' }}
          </button>
        </div>
      </div>
    </div>

    <!-- Edit Credential Modal -->
    <div v-if="showEditModal" class="modal-overlay" @mousedown="watchEditClickStart" @mouseup="confirmEditClickEnd">
      <div class="modal" @mousedown.stop @mouseup.stop>
        <div class="modal-header">
          <h3>Edit SMTP Credential</h3>
        </div>
        <div class="modal-body">
          <div class="form-group">
            <label class="form-label">Name</label>
            <input
              v-model="editForm.name"
              class="form-input"
              @keyup.enter="updateCredential"
            />
          </div>
          <div class="form-group">
            <label class="form-label">Username</label>
            <input
              v-model="editForm.username"
              class="form-input"
            />
            <p v-if="editUsernameInvalid" class="form-error">
              Invalid username — 3–64 chars: lowercase letters, digits, dots, dashes, underscores; must start with a letter or digit.
            </p>
          </div>
          <div class="form-group">
            <label class="form-label">Hostname <span style="font-weight: 400; color: var(--text-muted)">(optional)</span></label>
            <input
              v-model="editHostname"
              class="form-input"
              placeholder="Auto (server hostname for this connection type)"
            />
            <p v-if="editHostnameInvalid" class="form-error">
              Invalid hostname — 1–253 chars: letters, digits, dots, dashes, underscores; must start and end with a letter or digit.
            </p>
            <p v-else class="form-hint">
              Override the hostname shown in your connection settings. Leave empty to use the server hostname for the selected connection type.
            </p>
          </div>
        </div>
        <div class="modal-footer">
          <button class="btn btn-secondary" @click="showEditModal = false">Cancel</button>
          <button
            class="btn btn-primary"
            :disabled="saving || !editForm.name.trim() || !editForm.username.trim() || editHostnameInvalid"
            @click="updateCredential"
          >
            {{ saving ? 'Updating...' : 'Update' }}
          </button>
        </div>
      </div>
    </div>

    <!-- Show Credential Modal -->
    <div v-if="showCredentialModal" class="modal-overlay">
      <div class="modal">
        <div class="modal-header">
          <h3>SMTP Credential Created</h3>
        </div>
        <div class="modal-body">
          <p class="text-sm" style="color: var(--danger-600); font-weight: 500; margin-bottom: 12px;">
            {{ createdCredential?.message || "Save this password securely. It will not be shown again." }}
          </p>
          <div class="form-group">
            <label class="form-label">Host</label>
            <div class="code-block">{{ createdCredential?.host }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">Port</label>
            <div class="code-block">{{ createdCredential?.port }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">Encryption</label>
            <div class="code-block">{{ createdCredential?.encryption === 'starttls' ? 'STARTTLS (required)' : 'None — private network only' }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">Username</label>
            <div class="code-block">{{ createdCredential?.username }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">Password</label>
            <div class="code-block">{{ createdCredential?.password }}</div>
          </div>
          <button class="btn btn-secondary btn-sm mt-4" @click="copyCredential">
            {{ copied ? 'Copied!' : 'Copy Credentials' }}
          </button>
        </div>
        <div class="modal-footer">
          <button class="btn btn-primary" @click="closeCredentialModal">Done</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.api-docs-callout {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  padding: 16px 20px;
  margin-bottom: 20px;
}
.api-docs-text { display: flex; flex-direction: column; gap: 2px; }
.api-docs-text strong { font-size: 14px; color: var(--text-primary); }
.api-docs-text span { font-size: 13px; color: var(--text-secondary); }
.api-docs-links { display: flex; gap: 8px; flex-shrink: 0; }
.api-docs-links .btn { text-decoration: none; }
/* Credential usernames and allowed IPs are technical identifiers — render the
   table's bare <code> elements as mono chips on the tertiary surface. */
td code {
  font-family: var(--font-mono);
  font-size: 12px;
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-primary);
  border-radius: var(--radius-sm);
  padding: 2px 6px;
}
/* Domain-scope radio: any verified workspace domain vs a free-text allowlist. */
.cred-scope-toggle {
  display: flex;
  gap: 16px;
  flex-wrap: wrap;
}

.cred-scope-option {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 14px;
  color: var(--text-secondary);
  cursor: pointer;
}

.cred-scope-option input {
  cursor: pointer;
}

/* Connection-type radio cards: Internal (private networks) vs Public (Internet
   entry point). Card-styled variant of the cred-scope-toggle idiom; the radio
   itself stays visible and focusable — selection is mirrored onto the card. */
.cred-conn-cards {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}

.cred-conn-card {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  flex: 1 1 220px;
  padding: 10px 12px;
  background: var(--bg-tertiary);
  border: 1px solid var(--border-primary);
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.cred-conn-card input {
  margin-top: 2px;
  cursor: pointer;
  accent-color: var(--primary-500);
}

.cred-conn-card:focus-within {
  border-color: var(--primary-500);
}

.cred-conn-text {
  display: block;
  min-width: 0;
}

.cred-conn-text strong {
  display: block;
  font-size: 14px;
  color: var(--text-primary);
}

.cred-conn-text small {
  display: block;
  margin-top: 2px;
  font-size: 12px;
  line-height: 1.4;
  color: var(--text-muted);
}

.cred-conn-card-checked {
  border-color: var(--primary-500);
  background: var(--primary-50);
}

.cred-conn-card-disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.cred-conn-card-disabled input {
  cursor: not-allowed;
}

.cred-conn-unavailable {
  display: block;
  margin-top: 6px;
  font-size: 12px;
  color: var(--text-muted);
}
</style>
