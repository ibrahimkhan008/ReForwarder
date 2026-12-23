<script setup lang="ts">
import { RouterLink } from 'vue-router'

const points = [
  {
    title: 'The license matches the promise',
    body: 'AGPL-3.0-or-later means the software is free to run, study, and modify — and that anyone who turns it into a hosted service has to share their changes under the same terms. “Open” that only lasts until it becomes popular isn’t open.',
  },
  {
    title: 'Auditable end to end',
    body: 'The server that touches your mail, the dashboard that shows it to you, and the migrations that shape your database are all in one public repository. There is no “trusted” binary stage you can’t read.',
  },
  {
    title: 'Exit as a feature',
    body: 'Standard SQL schema, standard protocols, documented API. Choosing self-hosted software should never feel like choosing a new landlord — the door has to stay open.',
  },
  {
    title: 'Public development',
    body: 'Roadmap, backlog, and status history live in the repository next to the code. What is done, in progress, or missing is written down — not whispered in a sales call.',
  },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="oss-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Why open source</p>
      <h1 id="oss-heading" class="mk-h1 mt-4">Email is too important<br />to rent</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        Mail is your identity, your receipts, your password resets, and your archive of
        record. ReForwarder is open source so that the software mediating all of that can be
        inspected, self-hosted, and improved by the people who rely on it.
      </p>
    </section>

    <section class="mk-frame" aria-label="Open source commitments">
      <div class="mk-grid mk-grid-2">
        <div v-for="p in points" :key="p.title" class="mk-cell">
          <h2 class="mk-h3">{{ p.title }}</h2>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ p.body }}</p>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="license-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">License</p>
        <h2 id="license-heading" class="mk-h2 mt-3">GNU AGPL-3.0-or-later</h2>
        <p class="mk-lead max-w-2xl">
          The full license text ships with the source tree. In short: use it for anything,
          modify it for anything; distribute it (including as a network service) and the
          corresponding source must be offered under the same license. Attribution and
          third-party notices are preserved in the repository.
        </p>
        <div class="mt-6 flex flex-wrap gap-3">
          <a
            href="https://github.com/ReForwarder/ReForwarder/blob/main/LICENSE"
            class="btn btn-secondary"
            target="_blank"
            rel="noreferrer"
          >Read the license</a>
          <RouterLink to="/self-host" class="btn btn-primary">Deploy your instance</RouterLink>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="oss-cta">
      <div class="mk-section cta-block">
        <h2 id="oss-cta" class="mk-h2">Build with us</h2>
        <p class="mk-lead mx-auto max-w-xl">
          Bug reports, patches, and new ideas all start in the repository.
        </p>
        <div class="mt-8">
          <a
            href="https://github.com/ReForwarder/ReForwarder"
            class="btn btn-primary cta-btn"
            target="_blank"
            rel="noreferrer"
          >Open the repository</a>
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
</style>
