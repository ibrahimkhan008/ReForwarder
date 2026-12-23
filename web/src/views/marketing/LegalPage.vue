<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'

interface LegalDoc {
  title: string
  updated: string
  sections: { heading: string; body: string[] }[]
}

const DOCS: Record<string, LegalDoc> = {
  privacy: {
    title: 'Privacy policy',
    updated: '2026-12-23',
    sections: [
      {
        heading: 'The short version',
        body: [
          'ReForwarder is self-hosted software. When you run it, all data — accounts, messages, logs, and analytics — is stored on infrastructure you control. The project does not receive, process, or retain any of it.',
          'If you use an instance operated by someone else, that operator is the data controller for that deployment; this policy describes the software’s behavior, not an operator’s practices.',
        ],
      },
      {
        heading: 'What the software stores',
        body: [
          'Account data (email address, name, password hash or OAuth identity, two-factor credentials), workspace and membership records, message content and metadata required to deliver and display mail, delivery and engagement events, and administrative audit records.',
          'Everything is stored in the PostgreSQL database attached to your deployment. Nothing is transmitted to project maintainers or any third party by the software itself.',
        ],
      },
      {
        heading: 'Third-party services',
        body: [
          'Optional features may call services you configure — for example OAuth identity providers or DNS resolvers for domain verification. Those calls are made from your server using credentials you provide, and the relevant providers’ policies apply.',
        ],
      },
      {
        heading: 'Cookies and local storage',
        body: [
          'The dashboard uses a session token and theme preference in local storage. There are no analytics, advertising, or tracking scripts.',
        ],
      },
      {
        heading: 'Changes',
        body: [
          'Changes to this policy ship with the repository and take effect when you update your deployment.',
        ],
      },
    ],
  },
  terms: {
    title: 'Terms of service',
    updated: '2026-12-23',
    sections: [
      {
        heading: 'The software',
        body: [
          'ReForwarder is free software licensed under the GNU Affero General Public License v3.0 or later. Your use, modification, and distribution of the software are governed by that license, which is included in the source tree as the LICENSE file.',
        ],
      },
      {
        heading: 'No warranty',
        body: [
          'As provided by the license, the program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the license text for details.',
        ],
      },
      {
        heading: 'Acceptable use',
        body: [
          'You are responsible for how you use your deployment. Do not use it to send unsolicited bulk mail, to distribute malware, or in violation of the laws applicable to you. Your mail server’s reputation is yours to keep.',
        ],
      },
      {
        heading: 'Self-hosted instances',
        body: [
          'These terms describe the software. Operators who provide ReForwarder as a hosted service to other people set their own terms with those users, and under the AGPL must offer them the corresponding source.',
        ],
      },
    ],
  },
  security: {
    title: 'Security',
    updated: '2026-12-23',
    sections: [
      {
        heading: 'Reporting a vulnerability',
        body: [
          'Please report security issues privately through GitHub security advisories rather than a public issue. Include reproduction steps and affected components; you will get an acknowledgment and a remediation timeline.',
        ],
      },
      {
        heading: 'What ships in the box',
        body: [
          'Two-factor authentication (TOTP and WebAuthn/security keys) for accounts, recovery codes, role-based access control with per-workspace membership, scoped API keys with expiry, signed outbound webhooks, an administrative audit log, IP allowlist and blocklist controls, and a quarantine pipeline for suspicious inbound mail.',
        ],
      },
      {
        heading: 'Operator responsibilities',
        body: [
          'Self-hosting means the perimeter is yours: keep the server patched, put TLS on the dashboard and API, restrict database and Redis to the private network, and use strong relay credentials. The self-host guide covers each of these.',
        ],
      },
      {
        heading: 'Scope',
        body: [
          'The security surface is the repository itself — server, dashboard, and migrations. Third-party services you connect (identity providers, DNS) follow their own security processes.',
        ],
      },
    ],
  },
}

const route = useRoute()
const slug = computed(() => String(route.params.doc ?? 'privacy'))
const doc = computed(() => DOCS[slug.value] ?? DOCS.privacy)
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="legal-heading" style="padding-bottom: 2rem">
      <p class="mk-eyebrow">Legal</p>
      <h1 id="legal-heading" class="mk-h1 mt-4" style="font-size: 2rem">{{ doc.title }}</h1>
      <p class="mk-eyebrow mt-3">Last updated {{ doc.updated }}</p>
    </section>

    <section class="mk-frame legal-body" aria-label="Document">
      <div v-for="s in doc.sections" :key="s.heading" class="legal-section">
        <h2>{{ s.heading }}</h2>
        <p v-for="(p, i) in s.body" :key="i">{{ p }}</p>
      </div>
    </section>
  </div>
</template>

<style scoped>
.legal-body {
  max-width: none;
}
.legal-section {
  padding: 1.75rem 1.5rem;
  border-top: 1px solid var(--border-primary);
}
.legal-section:first-child {
  border-top: none;
}
@media (min-width: 768px) {
  .legal-section {
    padding: 1.75rem 2rem;
  }
}
.legal-section h2 {
  font-size: 1.125rem;
  font-weight: 600;
  letter-spacing: -0.01em;
}
.legal-section p {
  margin-top: 0.875rem;
  max-width: 46rem;
  font-size: 0.9375rem;
  line-height: 1.7;
  color: var(--text-secondary);
}
.legal-section p + p {
  margin-top: 0.625rem;
}
</style>
