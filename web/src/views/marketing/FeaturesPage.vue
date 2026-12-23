<script setup lang="ts">
import { RouterLink } from 'vue-router'

const features = [
  { slug: 'email-routing', icon: 'inbox', title: 'Email routing', blurb: 'Catch-alls, per-address rules, spam checks, and quarantine for incoming mail.' },
  { slug: 'webmail', icon: 'mail', title: 'Webmail', blurb: 'Folders, filters, search, and a composer — a full mailbox in the browser.' },
  { slug: 'smtp-relay', icon: 'send-1', title: 'SMTP relay', blurb: 'Outbound relay with per-workspace credentials and scoped keys.' },
  { slug: 'campaigns', icon: 'mega-phone', title: 'Campaigns', blurb: 'Newsletters with subscribers, lists, segments, and unsubscribe handling.' },
  { slug: 'templates', icon: 'brackets', title: 'Templates', blurb: 'Versioned, localizable templates with a visual builder and variables.' },
  { slug: 'webhooks', icon: 'webhook', title: 'Webhooks', blurb: 'Signed events for deliveries, bounces, and inbound mail — with a retry trail.' },
  { slug: 'automations', icon: 'split-route', title: 'Automations', blurb: 'Visual workflows: triggers, branches, delays, and actions.' },
  { slug: 'analytics', icon: 'graph-up', title: 'Analytics', blurb: 'Delivery, open, click, and bounce tracking across messages and campaigns.' },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="features-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Features</p>
      <h1 id="features-heading" class="mk-h1 mt-4">Everything email,<br />in one deployment</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        Each of these subsystems ships in the base product — none of them is a plan tier or
        an add-on.
      </p>
    </section>

    <section class="mk-frame" aria-label="Feature list">
      <div class="mk-grid mk-grid-2">
        <RouterLink v-for="f in features" :key="f.slug" :to="`/features/${f.slug}`" class="mk-cell feature-cell">
          <span class="feature-icon" aria-hidden="true">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor"><use :href="`#${f.icon}`" width="24" height="24" /></svg>
          </span>
          <h2 class="mk-h3 mt-3">{{ f.title }}</h2>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ f.blurb }}</p>
          <span class="learn-more">Learn more →</span>
        </RouterLink>
      </div>
    </section>
  </div>
</template>

<style scoped>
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
.learn-more {
  display: inline-block;
  margin-top: 1rem;
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--text-tertiary);
}
.feature-cell:hover .learn-more {
  color: var(--text-primary);
}
</style>
