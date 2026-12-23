<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink, useRoute } from 'vue-router'

interface FeatureDoc {
  eyebrow: string
  title: string
  lead: string
  capabilities: { title: string; body: string }[]
}

const DOCS: Record<string, FeatureDoc> = {
  'email-routing': {
    eyebrow: 'Feature · Inbound',
    title: 'Email routing',
    lead: 'Point your domain’s MX records at ReForwarder and decide, per address or per pattern, where every incoming message goes.',
    capabilities: [
      { title: 'Catch-all and exact rules', body: 'Route an entire domain to one destination, or match specific addresses — including plus-addressing and subaddress patterns.' },
      { title: 'Quarantine', body: 'Messages flagged by the spam pipeline land in a reviewable quarantine instead of your inbox, with one-click release or discard.' },
      { title: 'Forwarding to external addresses', body: 'Deliver to mailboxes on ReForwarder or forward onward to any external address, with SPF-friendly handling.' },
      { title: 'Full trail logging', body: 'Every inbound hop — receipt, decision, delivery — is logged and inspectable, so nothing disappears silently.' },
    ],
  },
  webmail: {
    eyebrow: 'Feature · Mailbox',
    title: 'Webmail',
    lead: 'A complete mailbox client served by your own server — no third-party webmail to trust with your messages.',
    capabilities: [
      { title: 'Folders and organization', body: 'Standard folder tree with move, flag, and bulk operations across conversations.' },
      { title: 'Filters', body: 'Sieve-style filter scripts: match on sender, subject, or headers and file, forward, or tag automatically.' },
      { title: 'Search', body: 'Fast search across folders so old messages stay findable without exporting anything.' },
      { title: 'Composer with identities', body: 'Send from any configured identity, with drafts and attachments handled server-side.' },
    ],
  },
  'smtp-relay': {
    eyebrow: 'Feature · Outbound',
    title: 'SMTP relay',
    lead: 'Give every service you run a way to send mail — through your server, with credentials you can scope and revoke.',
    capabilities: [
      { title: 'Per-workspace credentials', body: 'Each workspace gets its own relay credential set; one compromised service never exposes the rest.' },
      { title: 'Scoped API keys', body: 'Keys carry explicit scopes and expiry dates, and are auditable in the dashboard.' },
      { title: 'Delivery tracking', body: 'Every relayed message appears in message history with its delivery events — accepted, deferred, bounced.' },
      { title: 'Standard SMTP', body: 'Works with any language, framework, or MTA that can open an SMTP session. No SDK required.' },
    ],
  },
  campaigns: {
    eyebrow: 'Feature · Marketing',
    title: 'Campaigns',
    lead: 'Newsletters and bulk sends from your own infrastructure, with the list hygiene the big providers make you pay for.',
    capabilities: [
      { title: 'Subscribers, lists, and segments', body: 'Import and organize recipients, then target with attribute- and behavior-based segments.' },
      { title: 'Unsubscribe done properly', body: 'One-click list-unsubscribe headers plus a hosted preference center, so compliance is built in rather than bolted on.' },
      { title: 'Per-recipient analytics', body: 'Opens, clicks, bounces, and complaints tracked per campaign and per subscriber.' },
      { title: 'Templates and variables', body: 'Reuse the same versioned template library as transactional mail, with per-recipient variable substitution.' },
    ],
  },
  templates: {
    eyebrow: 'Feature · Content',
    title: 'Templates',
    lead: 'One source of truth for every email your product sends — versioned, localized, and editable without a redeploy.',
    capabilities: [
      { title: 'Version history', body: 'Every edit creates a version; roll back or diff without leaving the dashboard.' },
      { title: 'Localization', body: 'Per-language variants of each template, selected at send time by locale.' },
      { title: 'Visual builder', body: 'Assemble layouts in a drag-and-drop builder, or drop to raw HTML when you need full control.' },
      { title: 'Variables and preview', body: 'Render previews with sample data before anything ships to a real recipient.' },
    ],
  },
  webhooks: {
    eyebrow: 'Feature · Integration',
    title: 'Webhooks',
    lead: 'Everything that happens inside ReForwarder can be announced to your code, signed and retried.',
    capabilities: [
      { title: 'Delivery, bounce, and inbound events', body: 'Subscribe per workspace to exactly the event families your integration cares about.' },
      { title: 'Signatures', body: 'Each payload carries a timestamped HMAC signature header so your endpoint can verify the sender.' },
      { title: 'Retry trail', body: 'Failed attempts are logged with response codes and retried — and you can replay from the dashboard.' },
      { title: 'Outgoing and incoming logs', body: 'A dedicated logs area shows every webhook exchange, request and response, for debugging without printf.' },
    ],
  },
  automations: {
    eyebrow: 'Feature · Workflow',
    title: 'Automations',
    lead: 'A visual builder for the workflows that used to be cron jobs and duct-taped scripts.',
    capabilities: [
      { title: 'Event triggers', body: 'Start a workflow from deliveries, signups, bounces, or inbound mail.' },
      { title: 'Branches and delays', body: 'Condition nodes and wait steps model real follow-up sequences without code.' },
      { title: 'Actions', body: 'Send email, call webhooks, tag subscribers, and update records as workflow steps.' },
      { title: 'Execution history', body: 'Every run is recorded node-by-node, so you can see exactly where and why a workflow diverged.' },
    ],
  },
  analytics: {
    eyebrow: 'Feature · Insight',
    title: 'Analytics',
    lead: 'Delivery and engagement metrics computed from your own events — nothing leaves your database.',
    capabilities: [
      { title: 'Message-level tracking', body: 'Accepted, delivered, deferred, opened, clicked, bounced, and complained — per message.' },
      { title: 'Campaign rollups', body: 'Aggregate open and click rates per campaign with breakdowns by link.' },
      { title: 'Domain health', body: 'Per-domain deliverability signals so reputation problems surface before they cost you mail.' },
      { title: 'Audit trail', body: 'Administrative actions are recorded in an audit log — who changed what, and when.' },
    ],
  },
}

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))
const doc = computed(() => DOCS[slug.value])

const all = Object.entries(DOCS).map(([s, d]) => ({ slug: s, title: d.title }))
</script>

<template>
  <div>
    <template v-if="doc">
      <section class="mk-frame mk-hero" aria-labelledby="fd-heading" style="padding-bottom: 3rem">
        <p class="mk-eyebrow">{{ doc.eyebrow }}</p>
        <h1 id="fd-heading" class="mk-h1 mt-4">{{ doc.title }}</h1>
        <p class="mk-lead mx-auto max-w-2xl">{{ doc.lead }}</p>
      </section>

      <section class="mk-frame" aria-label="Capabilities">
        <div class="mk-grid mk-grid-2">
          <div v-for="c in doc.capabilities" :key="c.title" class="mk-cell">
            <h2 class="mk-h3">{{ c.title }}</h2>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ c.body }}</p>
          </div>
        </div>
      </section>

      <section class="mk-frame" aria-labelledby="fd-cta">
        <div class="mk-section cta-block">
          <h2 id="fd-cta" class="mk-h2">Included in every deployment</h2>
          <p class="mk-lead mx-auto max-w-xl">Free, self-hosted, and part of the base product — not a tier.</p>
          <div class="mt-8 flex flex-wrap justify-center gap-3">
            <RouterLink to="/self-host" class="btn btn-primary cta-btn">Deploy it</RouterLink>
            <RouterLink to="/features" class="btn btn-secondary cta-btn">All features</RouterLink>
          </div>
        </div>
      </section>
    </template>

    <section v-else class="mk-frame mk-hero" aria-labelledby="nf-heading">
      <p class="mk-eyebrow">404</p>
      <h1 id="nf-heading" class="mk-h1 mt-4">Unknown feature</h1>
      <p class="mk-lead">That feature page doesn’t exist. Try the feature overview instead.</p>
      <RouterLink to="/features" class="btn btn-primary mt-8">All features</RouterLink>
    </section>
  </div>
</template>

<style scoped>
.cta-btn {
  height: 2.75rem;
  padding-inline: 1.5rem;
  font-size: 0.9375rem;
}
.cta-block {
  text-align: center;
  border-top: 1px solid var(--border-primary);
}
</style>
