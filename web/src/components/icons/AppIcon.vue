<script setup lang="ts">
// Vue port of the Reloop `Icon` component (packages/ui/src/components/icon.tsx):
// renders a sprite symbol by id via <use href="#name">. The sprite itself is
// mounted once (IconSprite.vue in App.vue). Icons inherit color through
// currentColor; stroke symbols carry their own fill="none" + stroke attrs.
withDefaults(
  defineProps<{
    name: string
    viewBox?: string
    fill?: string
  }>(),
  { viewBox: '0 0 24 24', fill: 'currentColor' },
)
</script>

<template>
  <svg :viewBox="viewBox" :fill="fill" aria-hidden="true">
    <use :href="`#${name}`" width="24" height="24" />
  </svg>
</template>
