<script setup lang="ts">
import { RouterLink } from 'vue-router'

const included = [
  'Unlimited domains, routes, and mailboxes on your hardware',
  'Webmail, campaigns, templates, automations, and webhooks',
  'REST API with scoped API keys and signed events',
  'Per-workspace isolation with role-based access',
  'Audit log, two-factor authentication, and quarantine controls',
  'All future updates — no feature gated behind a tier',
]

const costs = [
  { what: 'The software', price: '$0', note: 'AGPL-3.0-or-later. Clone, run, modify.' },
  { what: 'A server', price: 'from ~$5/mo', note: 'Any 1–2 GB VPS moves meaningful mail volume.' },
  { what: 'A domain', price: '~$10/yr', note: 'You need one to receive mail — you likely have one.' },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="pricing-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Pricing</p>
      <h1 id="pricing-heading" class="mk-h1 mt-4">Free software.<br />Your hardware. No meter.</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        ReForwarder is open source, not a SaaS tier ladder. The whole product runs on the
        server you already pay for — there is no per-email fee to outgrow.
      </p>
    </section>

    <section class="mk-frame" aria-label="Plans">
      <div class="mk-grid mk-grid-2">
        <div class="mk-cell plan-card">
          <p class="plan-name">Self-hosted</p>
          <p class="plan-price">$0<span class="plan-period"> / forever</span></p>
          <p class="mt-2 text-sm" style="color: var(--text-secondary)">
            The complete platform, licensed under AGPL-3.0-or-later.
          </p>
          <ul class="plan-list">
            <li v-for="item in included" :key="item">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m5 13 4 4L19 7" /></svg>
              {{ item }}
            </li>
          </ul>
          <div class="mt-6 flex flex-wrap gap-3">
            <RouterLink to="/self-host" class="btn btn-primary">Deploy guide</RouterLink>
            <RouterLink to="/register" class="btn btn-secondary">Create an account</RouterLink>
          </div>
        </div>
        <div class="mk-cell plan-card">
          <p class="plan-name">What you actually pay</p>
          <p class="plan-price">Infra<span class="plan-period"> only</span></p>
          <ul class="cost-list">
            <li v-for="c in costs" :key="c.what">
              <div>
                <p class="cost-what">{{ c.what }}</p>
                <p class="cost-note">{{ c.note }}</p>
              </div>
              <p class="cost-price">{{ c.price }}</p>
            </li>
          </ul>
          <p class="mt-6 text-sm leading-6" style="color: var(--text-secondary)">
            Running a managed ReForwarder for others? The AGPL requires you to share your
            modified source — which is the only “fee” there is.
          </p>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="pricing-cta">
      <div class="mk-section cta-block">
        <h2 id="pricing-cta" class="mk-h2">Start with the server you have</h2>
        <div class="mt-8">
          <RouterLink to="/self-host" class="btn btn-primary cta-btn">Read the self-host guide</RouterLink>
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
.plan-card {
  display: flex;
  flex-direction: column;
}
.plan-name {
  font-size: 0.875rem;
  font-weight: 500;
  color: var(--text-secondary);
}
.plan-price {
  margin-top: 0.5rem;
  font-size: 2.5rem;
  font-weight: 600;
  letter-spacing: -0.03em;
}
.plan-period {
  font-size: 1rem;
  font-weight: 500;
  color: var(--text-tertiary);
  letter-spacing: 0;
}
.plan-list {
  list-style: none;
  margin: 1.5rem 0 0;
  padding: 0;
  display: grid;
  gap: 0.625rem;
}
.plan-list li {
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
  font-size: 0.9375rem;
  line-height: 1.5;
  color: var(--text-secondary);
}
.plan-list svg {
  flex-shrink: 0;
  margin-top: 0.2rem;
  color: var(--success-text);
}
.cost-list {
  list-style: none;
  margin: 1.5rem 0 0;
  padding: 0;
  display: grid;
  gap: 1.25rem;
}
.cost-list li {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 1rem;
  border-bottom: 1px solid var(--border-primary);
  padding-bottom: 1rem;
}
.cost-what {
  font-weight: 500;
  font-size: 0.9375rem;
}
.cost-note {
  margin-top: 0.25rem;
  font-size: 0.8125rem;
  color: var(--text-tertiary);
}
.cost-price {
  font-family: var(--font-mono);
  font-size: 0.875rem;
  white-space: nowrap;
}
.cta-block {
  text-align: center;
  border-top: 1px solid var(--border-primary);
}
</style>
