<script setup lang="ts">
import { RouterLink } from 'vue-router'

const requirements = [
  { what: 'Server', detail: 'Any Linux box or VPS with Docker; 1–2 GB RAM is enough to start.' },
  { what: 'Docker + Compose', detail: 'The stack ships as a Compose file: app, PostgreSQL 17, Redis 7.' },
  { what: 'A domain', detail: 'One whose MX records you can point at your server.' },
  { what: 'Outbound port 25', detail: 'Many VPS providers block it by default — ask them to unblock before deploying.' },
]

const postInstall = [
  'Sign in and add your first domain — the dashboard shows the exact MX, SPF, and DKIM records to publish.',
  'Create an inbound route (a catch-all or a specific address) so mail has somewhere to go.',
  'Issue a scoped SMTP credential if you plan to send, and a scoped API key if you plan to integrate.',
  'Point a TLS reverse proxy at the HTTP port and schedule certificate renewal — the same way you would for any internal service.',
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="selfhost-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Self-hosting</p>
      <h1 id="selfhost-heading" class="mk-h1 mt-4">Your servers.<br />Your mail. Ten minutes.</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        Everything ships in one repository: the Go server, the Vue dashboard, and a Compose
        file that wires up PostgreSQL and Redis. Clone it, start it, sign in.
      </p>
    </section>

    <section class="mk-frame" aria-labelledby="quickstart-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">Quickstart</p>
        <h2 id="quickstart-heading" class="mk-h2 mt-3">Three commands</h2>
        <div class="mt-8 mk-code">
<pre>git clone https://github.com/ReForwarder/ReForwarder.git
cd ReForwarder
docker compose up -d --build</pre>
        </div>
        <p class="mt-4 text-sm leading-6" style="color: var(--text-secondary)">
          The dashboard is served on port <strong>3000</strong> and the API on
          <strong>9000</strong>. Create the first admin account from the sign-up page and
          you’re in.
        </p>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="req-heading">
      <div class="mk-section" style="padding-top: 0">
        <p class="mk-eyebrow">Requirements</p>
        <h2 id="req-heading" class="mk-h2 mt-3">What you need before starting</h2>
        <ul class="req-list mt-8">
          <li v-for="r in requirements" :key="r.what" class="req-row">
            <p class="req-what">{{ r.what }}</p>
            <p class="req-detail">{{ r.detail }}</p>
          </li>
        </ul>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="after-heading">
      <div class="mk-section" style="padding-top: 0">
        <p class="mk-eyebrow">After install</p>
        <h2 id="after-heading" class="mk-h2 mt-3 max-w-2xl">First four things to configure</h2>
        <ol class="steps mt-8">
          <li v-for="(s, i) in postInstall" :key="s" class="step-row">
            <span class="step-n">{{ String(i + 1).padStart(2, '0') }}</span>
            <p class="text-sm leading-6" style="color: var(--text-secondary)">{{ s }}</p>
          </li>
        </ol>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="selfhost-cta">
      <div class="mk-section cta-block">
        <h2 id="selfhost-cta" class="mk-h2">Own your mail stack</h2>
        <div class="mt-8 flex flex-wrap justify-center gap-3">
          <RouterLink to="/register" class="btn btn-primary cta-btn">Create an account</RouterLink>
          <RouterLink to="/developers" class="btn btn-secondary cta-btn">Explore the API</RouterLink>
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
.mk-code pre {
  margin: 0;
  font-family: inherit;
}
.req-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border-top: 1px solid var(--border-primary);
}
.req-row {
  border-bottom: 1px solid var(--border-primary);
  padding: 1.125rem 0;
}
.req-what {
  font-weight: 500;
  font-size: 0.9375rem;
}
.req-detail {
  margin-top: 0.25rem;
  font-size: 0.875rem;
  color: var(--text-secondary);
}
.steps {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 1.125rem;
  max-width: 46rem;
}
.step-row {
  display: flex;
  gap: 1rem;
  align-items: baseline;
}
.step-n {
  font-family: var(--font-mono);
  font-size: 0.8125rem;
  color: var(--text-muted);
  flex-shrink: 0;
}
</style>
