<script setup lang="ts">
import { RouterLink } from 'vue-router'

const cases = [
  {
    icon: 'inbox',
    title: 'Inbound email as an API',
    body: 'Parse receipts, alerts, and replies by pointing a subdomain at ReForwarder and consuming the inbound webhook — no mailbox polling in your code.',
    to: '/features/email-routing',
  },
  {
    icon: 'mail',
    title: 'Team mailboxes and aliases',
    body: 'Give every teammate and every service a real address on your domain, with catch-alls and filters keeping noise sorted.',
    to: '/features/webmail',
  },
  {
    icon: 'send-1',
    title: 'Product transactional email',
    body: 'Sign-ups, password resets, and notifications sent through the SMTP relay or REST API, with versioned templates and delivery logs.',
    to: '/features/smtp-relay',
  },
  {
    icon: 'mega-phone',
    title: 'Newsletters you actually own',
    body: 'Run your publication on your own domain with proper list-unsubscribe headers and a hosted preference center.',
    to: '/features/campaigns',
  },
  {
    icon: 'split-route',
    title: 'Event-driven workflows',
    body: 'Webhooks in, automations out: welcome sequences, escalation chains, and follow-ups that run without a scheduler.',
    to: '/features/automations',
  },
  {
    icon: 'shield',
    title: 'Compliance-friendly archives',
    body: 'Full audit log, message history, and data that never leaves your jurisdiction — because the server is yours.',
    to: '/features/analytics',
  },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="uc-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Use cases</p>
      <h1 id="uc-heading" class="mk-h1 mt-4">What teams run on it</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        One deployment covers the inbound, outbound, and automation sides of email — these
        are the patterns it was built for.
      </p>
    </section>

    <section class="mk-frame" aria-label="Use case list">
      <div class="mk-grid mk-grid-3">
        <RouterLink v-for="c in cases" :key="c.title" :to="c.to" class="mk-cell uc-cell">
          <span class="uc-icon" aria-hidden="true">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor"><use :href="`#${c.icon}`" width="24" height="24" /></svg>
          </span>
          <h2 class="mk-h3 mt-3">{{ c.title }}</h2>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ c.body }}</p>
        </RouterLink>
      </div>
    </section>
  </div>
</template>

<style scoped>
.uc-cell {
  text-decoration: none;
  color: inherit;
  transition: background 0.15s ease;
}
.uc-cell:hover {
  background: var(--bg-hover);
}
.uc-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border-radius: 9px;
  border: 1px solid var(--border-primary);
  background: var(--bg-tertiary);
  color: var(--text-primary);
}
</style>
