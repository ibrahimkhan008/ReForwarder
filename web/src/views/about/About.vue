<script setup lang="ts">
import MdiIcon from '@/components/icons/MdiIcon.vue'
import { ref, onMounted } from 'vue'
import { infoApi, type AppInfo } from '../../api/info'

const loading = ref(true)
const appInfo = ref<AppInfo | null>(null)

const links = [
  { title: 'Website', url: 'https://reforwarder.com/', mdi: 'mdi-web' },
  { title: 'Documentation', url: 'https://github.com/ReForwarder/ReForwarder#readme', mdi: 'mdi-book-open-page-variant-outline' },
  { title: 'GitHub', url: 'https://github.com/ReForwarder/ReForwarder', mdi: 'mdi-github' },
]

// Capability groups — a high-level tour of what ReForwarder does, both outbound and inbound.
const capabilities = [
  {
    icon: 'mdi-send-outline',
    title: 'Outbound Email',
    items: [
      'REST API for transactional, batch & templated email',
      'Attachments, custom headers & scheduled sending',
      'Async delivery with automatic retries & priority queues',
    ],
  },
  {
    icon: 'mdi-inbox-arrow-down-outline',
    title: 'Inbound Email',
    items: [
      'Built-in SMTP receiver with TLS',
      'Webhook ingest with HMAC verification',
      'Message, header & attachment storage with forwarding',
    ],
  },
  {
    icon: 'mdi-file-document-multiple-outline',
    title: 'Templates & Campaigns',
    items: [
      'Versioned, multi-language templates',
      'Bulk campaigns with scheduling & targeting',
      'A/B testing with per-variant metrics',
    ],
  },
  {
    icon: 'mdi-account-group-outline',
    title: 'Contacts & Subscribers',
    items: [
      'Static & dynamic (segmented) subscriber lists',
      'CSV / JSON import with column mapping',
      'Bounce & complaint suppression, RFC 8058 unsubscribe',
    ],
  },
  {
    icon: 'mdi-shield-lock-outline',
    title: 'Security & Access',
    items: [
      'API keys with hashing, expiry & IP allowlisting',
      'JWT auth, RBAC & two-factor (TOTP)',
      'OAuth / SSO, rate limiting & session management',
    ],
  },
  {
    icon: 'mdi-chart-line',
    title: 'Analytics & Webhooks',
    items: [
      'Open & click tracking with delivery metrics',
      'Event-driven webhooks with retries & tracking',
      'Prometheus metrics and audit logs',
    ],
  },
]



onMounted(async () => {
  try {
    const res = await infoApi.get()
    appInfo.value = res.data.data
  } catch {
    // Non-critical
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <div>
    <div class="page-header">
      <h1>About ReForwarder</h1>
    </div>

    <div v-if="loading" class="loading-page">
      <div class="spinner"></div>
    </div>

    <template v-else>
      <!-- Hero -->
      <div class="card about-hero">
        <div class="card-body">
          <div class="hero-content">
            <img src="/logo.png" alt="ReForwarder" class="hero-logo" />
            <div>
              <h2 class="hero-title">ReForwarder</h2>
              <p class="hero-description">
                A self-hosted email infrastructure platform for managing domains, DNS authentication,
                and email forwarding — under your control. Based on the open-source Posta project.
              </p>
              <div class="hero-meta">
                <span v-if="appInfo" class="badge badge-info">
                  v{{ appInfo.version }}
                  <template v-if="appInfo.commit_id"> ({{ appInfo.commit_id.slice(0, 7) }})</template>
                </span>
                <span class="badge badge-secondary">AGPL-3.0</span>
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- Capabilities -->
      <div class="about-section">
        <h2 class="section-title">Capabilities</h2>
        <div class="features-grid">
          <div v-for="cap in capabilities" :key="cap.title" class="card feature-card">
            <div class="card-body">
              <h3 class="feature-title">
                <MdiIcon class="feature-icon" :glyph="cap.icon" />
                {{ cap.title }}
              </h3>
              <ul class="feature-list">
                <li v-for="item in cap.items" :key="item">{{ item }}</li>
              </ul>
            </div>
          </div>
        </div>
      </div>

      <!-- Links -->
      <div class="about-section">
        <h2 class="section-title">Resources</h2>
        <div class="card">
          <div class="card-body">
            <div class="links-grid">
              <a
                v-for="link in links"
                :key="link.url"
                :href="link.url"
                target="_blank"
                rel="noopener noreferrer"
                class="about-link"
              >
                <span class="about-link-left">
                  <MdiIcon class="about-link-icon" :glyph="link.mdi" />
                  <span class="about-link-title">{{ link.title }}</span>
                </span>
                <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
                  <path d="M6 3h7v7M13 3L3 13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>
                </svg>
              </a>
            </div>
          </div>
        </div>
      </div>

      <!-- Footer -->
      <div class="about-footer">
        <p class="about-powered">
          Powered by
          <a href="https://github.com/jkaninda/okapi" target="_blank" rel="noopener noreferrer">
            <span class="mdi mdi-github"><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><use href="#github" width="24" height="24"></use></svg></span> Okapi
          </a>
        </p>
        <p>&copy; {{ new Date().getFullYear() }} Jonas Kaninda and contributors</p>
      </div>
    </template>
  </div>
</template>

<style scoped>
.about-hero {
  margin-bottom: 24px;
}

.hero-content {
  display: flex;
  align-items: flex-start;
  gap: 20px;
}

.hero-logo {
  width: 72px;
  height: 72px;
  object-fit: contain;
  flex-shrink: 0;
}

.hero-title {
  /* Display moment (wordmark) — editorial serif per the brand type scale. */
  font-family: var(--font-display);
  font-size: 30px;
  font-weight: 400;
  letter-spacing: -0.01em;
  margin: 0 0 8px;
  color: var(--text-primary);
}

.hero-description {
  color: var(--text-secondary);
  line-height: 1.6;
  margin: 0 0 12px;
  max-width: 600px;
}

.hero-meta {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.about-section {
  margin-bottom: 24px;
}

.section-title {
  font-size: 18px;
  font-weight: 600;
  color: var(--text-primary);
  margin: 0 0 12px;
}

.features-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 16px;
}

.feature-card {
  margin: 0;
}

.feature-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  margin: 0 0 10px;
}

.feature-icon {
  font-size: 18px;
  color: var(--primary-600);
  line-height: 1;
}

.feature-list {
  margin: 0;
  padding: 0 0 0 18px;
  list-style: disc;
}

.feature-list li {
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.7;
}

.links-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 10px;
}

.about-link {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 14px;
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-tertiary);
  color: var(--text-primary);
  text-decoration: none;
  transition: all var(--transition, 150ms ease);
  font-size: 14px;
  font-weight: 500;
}

.about-link-left {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.about-link-icon {
  font-size: 18px;
  color: var(--text-muted);
  line-height: 1;
  flex-shrink: 0;
  transition: color var(--transition, 150ms ease);
}

.about-link:hover {
  background: var(--bg-hover);
  color: var(--primary-600);
}

.about-link:hover .about-link-icon {
  color: var(--primary-600);
}

.about-link svg {
  color: var(--text-muted);
  flex-shrink: 0;
}

.about-link:hover svg {
  color: var(--primary-600);
}

.about-footer {
  text-align: center;
  padding: 24px 0;
  color: var(--text-muted);
  font-size: 13px;
}

.about-powered {
  margin-bottom: 4px;
}

.about-powered a {
  color: var(--text-secondary);
  font-weight: 500;
  text-decoration: none;
  transition: color var(--transition, 150ms ease);
}

.about-powered a:hover {
  color: var(--primary-600);
}

.about-powered .mdi {
  font-size: 14px;
  vertical-align: -1px;
}
</style>
