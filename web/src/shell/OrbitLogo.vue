<script setup lang="ts">
// The logo: an orbit around a core with one satellite (design guide
// section 4). Colours come from the tokens, so it follows the theme.
import { remOf } from '@/utils/rem'

/** `size` is in the old pixel units (16 = 1rem); the logo is sized in rem. */
withDefaults(defineProps<{ size?: number }>(), { size: 30 })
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
    <circle cx="16" cy="16" r="12.5" class="ring" stroke-width="1.2" />
    <ellipse
      cx="16"
      cy="16"
      rx="12.5"
      ry="5"
      class="orbit"
      stroke-width="1.4"
      transform="rotate(-28 16 16)"
    />
    <circle cx="16" cy="16" r="3" class="core" />
    <circle cx="26.6" cy="10.2" r="1.8" class="moon" />
  </svg>
</template>

<style scoped>
.ring {
  stroke: var(--accent-line);
}
.orbit {
  stroke: var(--accent);
}
.core {
  fill: var(--accent);
}
.moon {
  fill: var(--text);
}
</style>
