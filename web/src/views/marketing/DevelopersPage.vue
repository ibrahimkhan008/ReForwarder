<script setup lang="ts">
import { RouterLink } from 'vue-router'

const surfaces = [
  {
    title: 'REST API',
    body: 'Versioned /api/v1 endpoints for every resource — messages, domains, routes, campaigns, templates, webhooks — with cursor pagination and a predictable response envelope.',
    code: `{
  "success": true,
  "data": { … }
}`,
  },
  {
    title: 'Scoped API keys',
    body: 'Issue keys per workspace with explicit scopes and expiry. A key for your billing service can read receipts and nothing else.',
    code: `Authorization: Bearer <api key>
X-Posta-Workspace-Id: <workspace id>`,
  },
  {
    title: 'Signed webhooks',
    body: 'Delivery, bounce, and inbound events are POSTed to your endpoints with a signing header and a retry trail you can inspect in the dashboard.',
    code: `POST /your/endpoint
X-ReForwarder-Signature: t=…,v1=…`,
  },
  {
    title: 'SMTP relay',
    body: 'Any language or framework that speaks SMTP can send through per-workspace relay credentials — no SDK required, ever.',
    code: `HOST smtp.your-server.example
PORT  2526
USER  workspace-scoped credential`,
  },
]
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="dev-heading" style="padding-bottom: 3rem">
      <p class="mk-eyebrow">Developers</p>
      <h1 id="dev-heading" class="mk-h1 mt-4">An email platform<br />that respects your code</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        The dashboard is a client of the same API you get. Four integration surfaces, no
        vendor SDK, and responses in plain JSON over plain HTTPS.
      </p>
    </section>

    <section class="mk-frame" aria-label="Integration surfaces">
      <div class="mk-grid mk-grid-2">
        <div v-for="s in surfaces" :key="s.title" class="mk-cell">
          <h2 class="mk-h3">{{ s.title }}</h2>
          <p class="mt-2 text-sm leading-6" style="color: var(--text-secondary)">{{ s.body }}</p>
          <div class="mk-code mt-4">
            <pre>{{ s.code }}</pre>
          </div>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="envelope-heading">
      <div class="mk-section">
        <p class="mk-eyebrow">Conventions</p>
        <h2 id="envelope-heading" class="mk-h2 mt-3 max-w-2xl">One envelope for every response</h2>
        <p class="mk-lead max-w-2xl">
          Successful responses wrap payloads in a stable envelope; list endpoints add
          pagination metadata; errors carry a machine-readable code alongside the human
          message. If you have written one client, you have written them all.
        </p>
        <div class="mk-code mt-8">
<pre>GET /api/v1/emails/42

{
  "success": true,
  "data": {
    "id": 42,
    "status": "delivered",
    "subject": "Your login code",
    …
  }
}

GET /api/v1/emails/424242

{
  "success": false,
  "data": null,
  "error": { "code": "not_found", … }
}</pre>
        </div>
      </div>
    </section>

    <section class="mk-frame" aria-labelledby="dev-cta">
      <div class="mk-section cta-block">
        <h2 id="dev-cta" class="mk-h2">Point your code at your own instance</h2>
        <div class="mt-8 flex flex-wrap justify-center gap-3">
          <RouterLink to="/self-host" class="btn btn-primary cta-btn">Deploy in ten minutes</RouterLink>
          <RouterLink to="/features/webhooks" class="btn btn-secondary cta-btn">See webhooks</RouterLink>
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
  white-space: pre;
}
</style>
