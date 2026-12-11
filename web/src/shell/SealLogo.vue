<script setup lang="ts">
// The logo: a round seal (design guide section 4). Inside, an E drawn as
// the panel itself: a spine with three short branches, each ending in a
// status dot, so a panel holding its services. Colours come from the
// tokens, so it follows the theme; the dots take the rose-to-champagne
// seal gradient.
import { useId } from 'vue'

import { remOf } from '@/utils/rem'

/** `size` is in the old pixel units (16 = 1rem); the logo is sized in rem. */
withDefaults(defineProps<{ size?: number }>(), { size: 30 })
const gradient = `seal-${useId()}`
</script>

<template>
  <svg
    :width="size"
    :height="size"
    :style="{ width: remOf(size), height: remOf(size) }"
    viewBox="0 0 32 32"
    fill="none"
    aria-hidden="true"
  >
    <defs>
      <linearGradient :id="gradient" x1="0" y1="0" x2="1" y2="1">
        <stop offset="0" class="seal-a" />
        <stop offset="1" class="seal-b" />
      </linearGradient>
    </defs>
    <circle cx="16" cy="16" r="13" class="rim" stroke-width="1.6" />
    <circle cx="16" cy="16" r="10.6" class="ring" stroke-width="1" />
    <path
      d="M12.5 10v12M12.5 10h4M12.5 16h4M12.5 22h4"
      class="tree"
      stroke-width="1.8"
      stroke-linecap="round"
    />
    <circle cx="19.6" cy="10" r="1.9" :fill="`url(#${gradient})`" />
    <circle cx="19.6" cy="16" r="1.9" :fill="`url(#${gradient})`" />
    <circle cx="19.6" cy="22" r="1.9" :fill="`url(#${gradient})`" />
  </svg>
</template>

<style scoped>
.rim,
.tree {
  stroke: var(--seal-a);
}
.ring {
  stroke: color-mix(in oklab, var(--seal-a) 45%, transparent);
}
.seal-a {
  stop-color: var(--seal-a);
}
.seal-b {
  stop-color: var(--seal-b);
}
</style>
