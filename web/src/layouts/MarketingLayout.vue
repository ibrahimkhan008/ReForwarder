<script setup lang="ts">
import { computed, ref } from 'vue'
import { RouterLink, RouterView } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { useThemeStore } from '../stores/theme'

const auth = useAuthStore()
const theme = useThemeStore()
const mobileOpen = ref(false)

const isDark = computed(() => theme.isDark)
const authed = computed(() => auth.isAuthenticated)

const nav = [
  { label: 'Features', to: '/features' },
  { label: 'Self-host', to: '/self-host' },
  { label: 'Developers', to: '/developers' },
  { label: 'Pricing', to: '/pricing' },
  { label: 'Open source', to: '/open-source' },
  { label: 'About', to: '/about' },
]

const footerColumns = [
  {
    group: 'Product',
    links: [
      { label: 'Features', to: '/features' },
      { label: 'Email routing', to: '/features/email-routing' },
      { label: 'Webmail', to: '/features/webmail' },
      { label: 'SMTP relay', to: '/features/smtp-relay' },
      { label: 'Campaigns', to: '/features/campaigns' },
      { label: 'Templates', to: '/features/templates' },
      { label: 'Webhooks', to: '/features/webhooks' },
      { label: 'Automations', to: '/features/automations' },
      { label: 'Analytics', to: '/features/analytics' },
    ],
  },
  {
    group: 'Developers',
    links: [
      { label: 'Overview', to: '/developers' },
      { label: 'REST API', to: '/developers' },
      { label: 'Webhooks', to: '/features/webhooks' },
      { label: 'SMTP relay', to: '/features/smtp-relay' },
      { label: 'Self-host guide', to: '/self-host' },
      { label: 'Use cases', to: '/use-cases' },
    ],
  },
  {
    group: 'Resources',
    links: [
      { label: 'Why open source', to: '/open-source' },
      { label: 'Blog', to: '/blog' },
      { label: 'Changelog', to: '/changelog' },
      { label: 'Use cases', to: '/use-cases' },
      { label: 'Security', to: '/security' },
      { label: 'Contact', to: '/contact' },
    ],
  },
  {
    group: 'Company',
    links: [
      { label: 'About', to: '/about' },
      { label: 'Pricing', to: '/pricing' },
      { label: 'Privacy policy', to: '/privacy' },
      { label: 'Terms of service', to: '/terms' },
      { label: 'License (AGPL-3.0)', to: '/open-source' },
    ],
  },
]

const year = new Date().getFullYear()

function toggleTheme() {
  theme.toggle()
}
</script>

<template>
  <div class="mk-page marketing-root">
    <header class="mk-header">
      <div class="mk-frame header-inner">
        <RouterLink to="/" class="brand" @click="mobileOpen = false">
          <span class="brand-mark" aria-hidden="true">R</span>
          <span class="brand-name">ReForwarder</span>
        </RouterLink>

        <nav class="nav-desktop" aria-label="Main">
          <RouterLink v-for="item in nav" :key="item.to" :to="item.to" class="mk-nav-link">
            {{ item.label }}
          </RouterLink>
        </nav>

        <div class="header-actions">
          <button
            type="button"
            class="icon-btn"
            :aria-label="isDark ? 'Switch to light theme' : 'Switch to dark theme'"
            @click="toggleTheme"
          >
            <svg v-if="isDark" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">
              <circle cx="12" cy="12" r="4" />
              <path d="M12 2v2m0 16v2M4.9 4.9l1.4 1.4m11.4 11.4 1.4 1.4M2 12h2m16 0h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
            </svg>
            <svg v-else width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
              <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
            </svg>
          </button>
          <a
            href="https://github.com/ReForwarder"
            class="icon-btn"
            aria-label="GitHub repository"
            target="_blank"
            rel="noreferrer"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><use href="#github" width="24" height="24" /></svg>
          </a>
          <RouterLink v-if="!authed" to="/login" class="btn btn-secondary btn-sm">Sign in</RouterLink>
          <RouterLink v-else to="/" class="btn btn-secondary btn-sm">Dashboard</RouterLink>
          <RouterLink to="/register" class="btn btn-primary btn-sm get-started">Get started</RouterLink>
          <button
            type="button"
            class="icon-btn nav-burger"
            aria-label="Toggle menu"
            :aria-expanded="mobileOpen"
            @click="mobileOpen = !mobileOpen"
          >
            <svg v-if="!mobileOpen" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M4 7h16M4 12h16M4 17h16" /></svg>
            <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="m6 6 12 12M18 6 6 18" /></svg>
          </button>
        </div>
      </div>

      <nav v-if="mobileOpen" class="nav-mobile" aria-label="Mobile">
        <RouterLink
          v-for="item in nav"
          :key="item.to"
          :to="item.to"
          class="mk-footer-link"
          @click="mobileOpen = false"
        >
          {{ item.label }}
        </RouterLink>
      </nav>
    </header>

    <main>
      <RouterView />
    </main>

    <footer class="site-footer">
      <div class="mk-frame footer-frame">
        <div class="footer-brand">
          <div class="brand">
            <span class="brand-mark" aria-hidden="true">R</span>
            <span class="brand-name">ReForwarder</span>
          </div>
          <p class="footer-tagline">
            Self-hosted email infrastructure. Receive, send, and automate email on your own
            servers — AGPL-3.0, no per-email fees, your data never leaves your infrastructure.
          </p>
          <p class="footer-copy">© {{ year }} ReForwarder contributors. AGPL-3.0-or-later.</p>
        </div>

        <div class="footer-columns">
          <nav v-for="(col, i) in footerColumns" :key="col.group" class="footer-col" :aria-label="col.group">
            <h2 class="footer-heading">{{ col.group }}</h2>
            <ul>
              <li v-for="link in col.links" :key="link.label">
                <RouterLink :to="link.to" class="mk-footer-link">{{ link.label }}</RouterLink>
              </li>
            </ul>
          </nav>
          <div v-if="footerColumns.length % 2 === 1" class="footer-col footer-col-pad" aria-hidden="true" />
        </div>

        <div class="footer-wordmark" aria-hidden="true">ReForwarder</div>
      </div>
    </footer>
  </div>
</template>

<style scoped>
.header-inner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  min-height: 64px;
  padding-inline: 1.5rem;
}

.brand {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  color: var(--text-primary);
  text-decoration: none;
}
.brand-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 6px;
  background: var(--btn-primary-bg);
  color: var(--btn-primary-fg);
  font-size: 0.75rem;
  font-weight: 700;
}
.brand-name {
  font-size: 0.9375rem;
  font-weight: 600;
  letter-spacing: -0.01em;
}

.nav-desktop {
  display: none;
  align-items: center;
  gap: 0.25rem;
}
@media (min-width: 1024px) {
  .nav-desktop {
    display: flex;
  }
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}
.icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: 8px;
  color: var(--text-secondary);
  background: transparent;
  border: none;
  cursor: pointer;
  transition: background 0.15s ease, color 0.15s ease;
}
.icon-btn:hover {
  color: var(--text-primary);
  background: var(--bg-hover);
}
.get-started {
  display: none;
}
@media (min-width: 640px) {
  .get-started {
    display: inline-flex;
  }
}
.nav-burger {
  display: inline-flex;
}
@media (min-width: 1024px) {
  .nav-burger {
    display: none;
  }
}

.nav-mobile {
  border-top: 1px solid var(--border-primary);
  padding: 0.5rem 1.5rem 1rem;
  display: grid;
}
@media (min-width: 1024px) {
  .nav-mobile {
    display: none;
  }
}

.site-footer {
  background: var(--bg-primary);
  color: var(--text-primary);
  margin-top: 5rem;
}
.footer-frame {
  padding-bottom: 2.5rem;
}
.footer-brand {
  padding: 4rem 1.5rem 3rem;
}
.footer-tagline {
  max-width: 34rem;
  margin-top: 1rem;
  font-size: 0.875rem;
  line-height: 1.6;
  color: var(--text-secondary);
}
.footer-copy {
  margin-top: 1.5rem;
  font-size: 0.8125rem;
  color: var(--text-muted);
}

.footer-columns {
  display: grid;
  grid-template-columns: 1fr;
  border-top: 1px solid var(--border-primary);
}
@media (min-width: 768px) {
  .footer-columns {
    grid-template-columns: repeat(2, 1fr);
  }
}
@media (min-width: 1024px) {
  .footer-columns {
    grid-template-columns: repeat(4, 1fr);
  }
}
.footer-col {
  border-bottom: 1px solid var(--border-primary);
}
@media (min-width: 768px) {
  .footer-col:nth-child(odd) {
    border-right: 1px solid var(--border-primary);
  }
}
@media (min-width: 1024px) {
  .footer-col {
    border-right: 1px solid var(--border-primary);
  }
  .footer-col:last-child {
    border-right: none;
  }
}
.footer-heading {
  padding: 0.875rem 1.5rem;
  border-bottom: 1px solid var(--border-primary);
  font-size: 0.75rem;
  font-weight: 500;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--text-primary);
}
.footer-col ul {
  list-style: none;
  margin: 0;
  padding: 0;
}
.footer-col li .mk-footer-link {
  padding-inline: 1.5rem;
}
.footer-col-pad {
  display: none;
}

.footer-wordmark {
  padding: 3rem 1.5rem 0;
  font-size: clamp(3rem, 12vw, 9rem);
  font-weight: 600;
  letter-spacing: -0.04em;
  line-height: 1;
  color: var(--text-primary);
  opacity: 0.08;
  user-select: none;
  white-space: nowrap;
  overflow: hidden;
}
</style>
