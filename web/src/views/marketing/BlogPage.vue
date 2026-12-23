<script setup lang="ts">
// Public blog shell. No posts exist yet — the empty state is honest until the
// first write-up lands; posts will live under /blog/<slug> via this page.
</script>

<template>
  <div>
    <section class="mk-frame mk-hero" aria-labelledby="blog-heading">
      <p class="mk-eyebrow">Blog</p>
      <h1 id="blog-heading" class="mk-h1 mt-4">Notes from the project</h1>
      <p class="mk-lead mx-auto max-w-2xl">
        Engineering write-ups, release notes, and guides for running your own mail
        infrastructure. First posts are being written.
      </p>
    </section>

    <section class="mk-frame" aria-label="Posts">
      <div class="empty-state">
        <svg width="28" height="28" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><use href="#file" width="24" height="24" /></svg>
        <p class="empty-title">No posts yet</p>
        <p class="empty-body">
          Nothing published so far. In the meantime, the changelog tracks what ships, and the
          self-host guide covers everything needed to run an instance.
        </p>
        <div class="mt-6 flex flex-wrap justify-center gap-3">
          <a
            href="https://github.com/ReForwarder/ReForwarder/releases"
            class="btn btn-secondary btn-sm"
            target="_blank"
            rel="noreferrer"
          >Release notes</a>
          <a href="/self-host" class="btn btn-primary btn-sm">Self-host guide</a>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.empty-state {
  border: 1px solid var(--border-primary);
  border-radius: var(--radius-lg, 16px);
  background: var(--bg-tertiary);
  padding: 4rem 2rem;
  text-align: center;
  color: var(--text-secondary);
}
.empty-title {
  margin-top: 1rem;
  font-weight: 600;
  color: var(--text-primary);
}
.empty-body {
  margin: 0.5rem auto 0;
  max-width: 30rem;
  font-size: 0.875rem;
  line-height: 1.6;
}
</style>
