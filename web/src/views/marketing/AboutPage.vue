<script setup lang="ts">
import { RouterLink } from 'vue-router'

const principles = [
  {
    title: 'Self-hosting is the feature',
    body: 'Every design decision starts from “would this still work with no cloud account?” If a feature needs a vendor, it doesn’t ship.',
  },
  {
    title: 'Boring, inspectable technology',
    body: 'Go, Postgres, Redis, Docker. Standard protocols — SMTP, IMAP-ish webmail, REST. No proprietary formats to migrate away from later.',
  },
  {
    title: 'Open source, for real',
    body: 'AGPL-3.0-or-later, public repository, public roadmap. The license keeps ReForwarder open even for people who modify it.',
  },
  {
    title: 'Privacy by architecture',
    body: 'We don’t want your mail. The software is built so that the operator — you — is the only party with the data.',
  },
]

const facts = [
  { label: 'License', value: 'AGPL-3.0-or-later' },
  { label: 'Language', value: 'Go 1.27 backend · Vue 3 dashboard' },
  { label: 'Storage', value: 'PostgreSQL + Redis' },
  { label: 'Deployment', value: 'Docker Compose, any VPS' },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="about-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">About</p>
      <h1 id="about-heading" class="mk-h1 mt-4">Email infrastructure<br />you can own</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        ReForwarder exists because the alternatives all end the same way: a metered API, a
        retention policy you didn’t write, and a pricing page that changes faster than your
        volume does. We think email — thirty years old, fully standardized — should run on
        your own server, for free, forever.
      </p>
    </section>

    <section class="mk-frame" aria-labelledby="principles-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">Principles</p>
        <h2 id="principles-heading" class="mk-h2 mt-3 max-w-2xl">What the project optimizes for</h2>
        <div class="mk-grid mk-grid-2 mt-10">
          <div v-for="p in principles" :key="p.title" class="mk-cell">
            <h3 class="mk-h3">{{ p.title }}</h3>
            <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ p.body }}</p>
          </div>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="facts-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">The stack</p>
        <h2 id="facts-heading" class="mk-h2 mt-3">Boring on purpose</h2>
        <dl class="facts mt-8">
          <div v-for="f in facts" :key="f.label" class="fact-row">
            <dt>{{ f.label }}</dt>
            <dd>{{ f.value }}</dd>
          </div>
        </dl>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="about-cta">
      <div class="mk-section cta-block">
        <h2 id="about-cta" class="mk-h2">See it for yourself</h2>
        <div class="mt-8 flex flex-wrap justify-center gap-3">
          <RouterLink to="/self-host" class="btn btn-primary cta-btn">Self-host it</RouterLink>
          <RouterLink to="/contact" class="btn btn-secondary cta-btn">Get in touch</RouterLink>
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
.cta-block {
  text-align: center;
  border-top: 1px solid var(--border-primary);
}
.facts {
  margin: 0;
  border-top: 1px solid var(--border-primary);
}
.fact-row {
  display: flex;
  justify-content: space-between;
  gap: 1.5rem;
  border-bottom: 1px solid var(--border-primary);
  padding: 1rem 0;
}
.fact-row dt {
  font-size: 0.875rem;
  color: var(--text-tertiary);
}
.fact-row dd {
  margin: 0;
  font-size: 0.9375rem;
  font-weight: 500;
  text-align: right;
}
</style>
