<script setup lang="ts">
import { ref } from 'vue'
import { RouterLink } from 'vue-router'

const features = [
  {
    icon: 'inbox',
    title: 'Email routing',
    body: 'Point a domain’s MX at ReForwarder and route incoming mail with catch-alls, per-address rules, and a quarantine that keeps suspicious mail out of sight until you act on it.',
    to: '/features/email-routing',
  },
  {
    icon: 'mail',
    title: 'Webmail',
    body: 'A full mailbox for every identity — folders, filters, search, and a composer, served from your own infrastructure.',
    to: '/features/webmail',
  },
  {
    icon: 'send-1',
    title: 'SMTP relay',
    body: 'Relay outbound mail through per-workspace credentials with scoped keys, so every service you run can send without sharing one master secret.',
    to: '/features/smtp-relay',
  },
  {
    icon: 'mega-phone',
    title: 'Campaigns',
    body: 'Newsletters and bulk sends with subscribers, lists, segments, unsubscribe handling, and per-recipient analytics.',
    to: '/features/campaigns',
  },
  {
    icon: 'brackets',
    title: 'Templates',
    body: 'Versioned, localizable email templates with a visual builder and variables — one source of truth for transactional mail.',
    to: '/features/templates',
  },
  {
    icon: 'webhook',
    title: 'Webhooks',
    body: 'Signed delivery, bounce, and inbound events pushed to your endpoints — with a full retry log you can inspect.',
    to: '/features/webhooks',
  },
  {
    icon: 'split-route',
    title: 'Automations',
    body: 'Visual workflow builder: trigger on events, branch on conditions, and act with email, webhooks, and delays.',
    to: '/features/automations',
  },
  {
    icon: 'graph-up',
    title: 'Analytics',
    body: 'Delivery, open, click, and bounce tracking per message, campaign, and domain — stored on your servers, not someone else’s.',
    to: '/features/analytics',
  },
]

const steps = [
  {
    n: '01',
    title: 'Point DNS at your instance',
    body: 'Add a domain, publish the MX and SPF records ReForwarder shows you, and inbound mail starts arriving on your hardware.',
  },
  {
    n: '02',
    title: 'Route and deliver',
    body: 'Catch-alls and address rules forward mail to inboxes or external addresses; spam checks and quarantine keep the bad ones out.',
  },
  {
    n: '03',
    title: 'Automate and integrate',
    body: 'Webhooks and a REST API hand every event to your code; automations act on them without you writing a scheduler.',
  },
]

const faqs = [
  {
    q: 'Is ReForwarder really self-hosted?',
    a: 'Yes. You run the server, the Postgres database, and Redis — via Docker Compose or any scheduler you like. Mail, logs, and analytics all stay on infrastructure you control.',
  },
  {
    q: 'What license is it under?',
    a: 'AGPL-3.0-or-later. You can use it, modify it, and self-host it freely; if you offer it as a network service, the source of your modified version must be shared under the same license.',
  },
  {
    q: 'Do I need to be an email expert?',
    a: 'No. The dashboard walks you through domain verification with the exact DNS records to publish, and routing rules are configured in plain language.',
  },
  {
    q: 'How much does it cost?',
    a: 'The software is free. Your costs are the server you run it on and your domain — there are no per-email fees, seat licenses, or tiers gating features.',
  },
]

const openFaq = ref<number | null>(0)
</script>

<template>
  <div>
    <!-- Hero -->
    <section class="mk-frame mk-hero" aria-labelledby="home-heading">
      <p class="mk-eyebrow">Self-hosted email infrastructure</p>
      <h1 id="home-heading" class="mk-h1 mt-4">
        Email on your servers.<br />
        Every feature. No fees.
      </h1>
      <p class="mk-lead mx-auto max-w-2xl">
        ReForwarder gives you email forwarding, webmail, campaigns, and webhooks on
        infrastructure you own — an open-source platform instead of a metered API.
      </p>
      <div class="mt-9 flex flex-wrap items-center justify-center gap-3">
        <RouterLink to="/register" class="btn btn-primary cta-btn">Create an account</RouterLink>
        <RouterLink to="/self-host" class="btn btn-secondary cta-btn">Self-host ReForwarder</RouterLink>
      </div>
      <p class="mt-3 text-sm" style="color: var(--text-tertiary)">
        Free and open source · AGPL-3.0 · Your data never leaves your servers.
      </p>
    </section>

    <!-- Feature grid -->
    <section class="mk-frame" aria-labelledby="features-heading">
      <div class="mk-section pb-0">
        <p class="mk-eyebrow">The platform</p>
        <h2 id="features-heading" class="mk-h2 mt-3 max-w-2xl">
          One server replaces a stack of subscriptions
        </h2>
      </div>
      <div class="mk-grid mk-grid-2 mt-10">
        <RouterLink v-for="f in features" :key="f.title" :to="f.to" class="mk-cell feature-cell">
          <span class="feature-icon" aria-hidden="true">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor"><use :href="`#${f.icon}`" width="24" height="24" /></svg>
          </span>
          <h3 class="mk-h3 mt-3">{{ f.title }}</h3>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ f.body }}</p>
        </RouterLink>
      </div>
    </section>

    <!-- How it works -->
    <section class="mk-frame" aria-labelledby="how-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">How it works</p>
        <h2 id="how-heading" class="mk-h2 mt-3 max-w-2xl">From DNS record to delivered mail</h2>
        <div class="mk-grid mk-grid-3 mt-10">
          <div v-for="s in steps" :key="s.n" class="mk-cell">
            <span class="step-n">{{ s.n }}</span>
            <h3 class="mk-h3 mt-3">{{ s.title }}</h3>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ s.body }}</p>
          </div>
        </div>
      </div>
    </section>

    <!-- Developer strip -->
    <section class="mk-frame" aria-labelledby="dev-heading">
      <div class="mk-section dev-strip">
        <div class="dev-copy">
          <p class="mk-eyebrow">Built API-first</p>
          <h2 id="dev-heading" class="mk-h2 mt-3">Everything the dashboard does, the API does too</h2>
          <p class="mk-lead">
            Every screen in the dashboard is backed by the same versioned REST API you get to
            call: predictable JSON envelopes, scoped API keys, and signed webhooks. Script it,
            automate it, or build your own front end on top.
          </p>
          <RouterLink to="/developers" class="btn btn-secondary mt-6">Read the developer guide</RouterLink>
        </div>
        <div class="dev-code">
          <div class="mk-code">
<pre>$ curl -s https://your-server.example/api/v1/messages \
    -H "Authorization: Bearer $API_KEY" \
    -H "X-Posta-Workspace-Id: $WORKSPACE"

{
  "success": true,
  "data": {
    "items": [ … ],
    "pageable": { "page": 0, "totalPages": 4 }
  }
}</pre>
          </div>
        </div>
      </div>
    </section>

    <!-- Why self-host -->
    <section class="mk-frame" aria-labelledby="why-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">Why self-host</p>
        <h2 id="why-heading" class="mk-h2 mt-3 max-w-2xl">Three reasons teams run their own mail</h2>
        <div class="mk-grid mk-grid-3 mt-10">
          <div class="mk-cell">
            <h3 class="mk-h3">Privacy by architecture</h3>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">
              Message bodies, attachments, and logs live in your Postgres, not in a vendor’s
              retention window. There is no third party to subpoena.
            </p>
          </div>
          <div class="mk-cell">
            <h3 class="mk-h3">Cost that stops growing</h3>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">
              A $10 VPS moves more mail than a $100/month plan covers — and there is no
              overage invoice when a campaign goes well.
            </p>
          </div>
          <div class="mk-cell">
            <h3 class="mk-h3">Control and portability</h3>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">
              Standard SQL, Docker images, and a documented REST API. Inspect everything,
              export everything, leave whenever you want — the door is the point.
            </p>
          </div>
        </div>
      </div>
    </section>

    <!-- CTA -->
    <section class="mk-frame" aria-labelledby="cta-heading">
      <div class="mk-section cta-block">
        <h2 id="cta-heading" class="mk-h2">Run your own email infrastructure today</h2>
        <p class="mk-lead mx-auto max-w-xl">
          Clone the repository, start the stack, and be routing mail in minutes.
        </p>
        <div class="mt-8 flex flex-wrap items-center justify-center gap-3">
          <RouterLink to="/self-host" class="btn btn-primary cta-btn">Self-host guide</RouterLink>
          <RouterLink to="/register" class="btn btn-secondary cta-btn">Create an account</RouterLink>
        </div>
      </div>
    </section>

    <!-- FAQ -->
    <section class="mk-frame" aria-labelledby="faq-heading">
      <div class="mk-section" style="padding-top: 0">
        <h2 id="faq-heading" class="mk-h2 mt-3">Frequently asked questions</h2>
        <div class="mt-8">
          <div v-for="(item, i) in faqs" :key="item.q" class="mk-faq-item">
            <button type="button" class="faq-q" :aria-expanded="openFaq === i" @click="openFaq = openFaq === i ? null : i">
              {{ item.q }}
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" :style="{ transform: openFaq === i ? 'rotate(180deg)' : 'none' }">
                <path d="m6 9 6 6 6-6" />
              </svg>
            </button>
            <p v-if="openFaq === i" class="faq-a">{{ item.a }}</p>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.cta-btn {
  height: 2.75rem;
  padding-inline: 1.5rem;
  font-size: 0.9375rem;
}

.feature-cell {
  text-decoration: none;
  color: inherit;
  transition: background 0.15s ease;
}
.feature-cell:hover {
  background: var(--bg-hover);
}
.feature-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  border-radius: 10px;
  border: 1px solid var(--border-primary);
  background: var(--bg-tertiary);
  color: var(--text-primary);
}

.step-n {
  font-family: var(--font-mono);
  font-size: 0.8125rem;
  color: var(--text-muted);
}

.dev-strip {
  display: grid;
  gap: 3rem;
  align-items: center;
}
@media (min-width: 1024px) {
  .dev-strip {
    grid-template-columns: 1.1fr 1fr;
  }
}
.dev-copy {
  max-width: 34rem;
}
.dev-code {
  min-width: 0;
}
.mk-code pre {
  margin: 0;
  white-space: pre;
  font-family: inherit;
}

.cta-block {
  text-align: center;
  border-top: 1px solid var(--border-primary);
}

.faq-q {
  display: flex;
  width: 100%;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  text-align: left;
  font-size: 1rem;
  font-weight: 500;
  color: var(--text-primary);
  background: transparent;
  border: none;
  cursor: pointer;
  padding: 0;
}
.faq-q svg {
  flex-shrink: 0;
  transition: transform 0.2s ease;
  color: var(--text-muted);
}
.faq-a {
  margin-top: 0.875rem;
  max-width: 44rem;
  font-size: 0.9375rem;
  line-height: 1.65;
  color: var(--text-secondary);
}
</style>
