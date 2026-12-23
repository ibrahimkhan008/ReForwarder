<script setup lang="ts">
import { RouterLink } from 'vue-router'

const channels = [
  {
    title: 'Bug reports and features',
    body: 'Open an issue in the repository — the backlog and roadmap live there too, so you can see what is already planned.',
    href: 'https://github.com/ReForwarder/ReForwarder/issues',
    label: 'GitHub issues',
    external: true,
  },
  {
    title: 'Security disclosures',
    body: 'Found a vulnerability? Report it privately through a GitHub security advisory rather than a public issue.',
    href: 'https://github.com/ReForwarder/ReForwarder/security/advisories',
    label: 'Security advisories',
    external: true,
  },
  {
    title: 'Self-hosting questions',
    body: 'The self-host guide covers deployment, DNS, and first-run configuration in detail.',
    href: '/self-host',
    label: 'Self-host guide',
    external: false,
  },
  {
    title: 'How the product works',
    body: 'Feature pages describe every subsystem — routing, webmail, campaigns, webhooks — in plain language.',
    href: '/features',
    label: 'Feature overview',
    external: false,
  },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="contact-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Contact</p>
      <h1 id="contact-heading" class="mk-h1 mt-4">Talk to the project</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        ReForwarder is developed in the open, so the fastest way to reach the people behind
        it is through the repository itself.
      </p>
    </section>

    <section class="mk-frame" aria-label="Contact channels">
      <div class="mk-grid mk-grid-2">
        <div v-for="c in channels" :key="c.title" class="mk-cell">
          <h2 class="mk-h3">{{ c.title }}</h2>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ c.body }}</p>
          <a
            v-if="c.external"
            :href="c.href"
            class="btn btn-secondary mt-4"
            target="_blank"
            rel="noreferrer"
          >{{ c.label }}</a>
          <RouterLink v-else :to="c.href" class="btn btn-secondary mt-4">{{ c.label }}</RouterLink>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.mk-cell .btn {
  height: 2.25rem;
  padding-inline: 1rem;
  font-size: 0.8125rem;
}
</style>
