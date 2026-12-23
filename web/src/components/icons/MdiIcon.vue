<script setup lang="ts">
// Runtime glyph resolution for icons whose name is computed at runtime
// (sort arrows, status tables, node palettes): renders the sprite symbol for a
// legacy "mdi-*" glyph name (or "mdi-x mdi-spin" combinations). Static
// equivalents were converted directly in the templates. See glyph-map.ts.
import { computed } from 'vue'
import { INLINE_GLYPHS, SPRITE_IDS } from './glyph-map'

const props = defineProps<{ glyph?: string }>()

const svgHtml = computed(() => {
  const glyph = props.glyph ?? ''
  const base = glyph.split(' ').find((c) => c.startsWith('mdi-'))?.slice(4) ?? ''
  if (!base) return ''
  const spin = glyph.includes('mdi-spin') ? ' class="mdi-spin-icon"' : ''
  const wrap = (inner: string) =>
    `<svg${spin} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">${inner}</svg>`
  if (SPRITE_IDS[base]) return wrap(`<use href="#${SPRITE_IDS[base]}" width="24" height="24"></use>`)
  if (INLINE_GLYPHS[base]) return wrap(INLINE_GLYPHS[base])
  return ''
})
</script>

<template>
  <!-- eslint-disable-next-line vue/no-v-html — static markup from glyph-map.ts -->
  <span class="mdi" v-html="svgHtml" />
</template>
