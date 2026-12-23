<script setup lang="ts">
// Public changelog. Highlights of notable shipped work, kept short and
// factual; full history lives in the repository's status ledgers.
const entries = [
  {
    date: '2026-12-23',
    title: 'Reloop-inspired dashboard design system',
    body: 'The dashboard adopts a new monochrome design system — semantic tokens, hairline borders, and a 263-symbol SVG icon sprite replacing the icon webfont. Light and dark themes both restyled; no behavior changed.',
    tags: ['dashboard'],
  },
  {
    date: '2026-12-23',
    title: 'Public marketing site ships in the app',
    body: 'The landing pages you are reading now are served by the same binary as the dashboard: home, pricing, features, self-host guide, developer overview, and legal pages — no separate site to deploy.',
    tags: ['web'],
  },
  {
    date: '2026-12',
    title: 'Reference-parity wave',
    body: 'Ten capabilities across tracking domains, activity timelines, preference centers, and more reached feature parity in the core product, with ledgers and golden route contracts updated.',
    tags: ['api', 'backend'],
  },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="cl-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Changelog</p>
      <h1 id="cl-heading" class="mk-h1 mt-4">What’s shipped</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        Highlights of recent work. The complete history lives in the repository.
      </p>
    </section>

    <section class="mk-frame" aria-label="Changelog entries">
      <article v-for="e in entries" :key="e.title" class="entry">
        <div class="entry-meta">
          <time>{{ e.date }}</time>
          <span class="entry-tags">
            <span v-for="t in e.tags" :key="t" class="tag">{{ t }}</span>
          </span>
        </div>
        <h2 class="entry-title">{{ e.title }}</h2>
        <p class="entry-body">{{ e.body }}</p>
      </article>
    </section>
  </div>
</template>

<style scoped>
.entry {
  border-top: 1px solid var(--border-primary);
  padding: 2.25rem 1.5rem;
}
@media (min-width: 768px) {
  .entry {
    padding: 2.25rem 2rem;
  }
}
.entry-meta {
  display: flex;
  align-items: center;
  gap: 0.75rem;
}
time {
  font-family: var(--font-mono);
  font-size: 0.8125rem;
  color: var(--text-tertiary);
}
.tag {
  display: inline-block;
  padding: 0.125rem 0.5rem;
  border: 1px solid var(--border-primary);
  border-radius: 999px;
  font-size: 0.6875rem;
  font-weight: 500;
  color: var(--text-secondary);
}
.entry-title {
  margin-top: 0.875rem;
  font-size: 1.25rem;
  font-weight: 600;
  letter-spacing: -0.015em;
}
.entry-body {
  margin-top: 0.625rem;
  max-width: 46rem;
  font-size: 0.9375rem;
  line-height: 1.65;
  color: var(--text-secondary);
}
</style>
