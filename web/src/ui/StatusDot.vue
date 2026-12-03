<script setup lang="ts">
// A small round status marker. Colour is never the only signal: the state
// word always sits next to it.
import type { Tone } from '@/status/present'
import { remOf } from '@/utils/rem'

/** `size` is in the old pixel units (16 = 1rem); the dot is sized in rem. */
withDefaults(defineProps<{ tone: Tone; size?: number }>(), { size: 6 })
</script>

<template>
  <span
    class="dot"
    :class="`dot-${tone}`"
    :style="{ width: remOf(size), height: remOf(size) }"
    aria-hidden="true"
    :data-tone="tone"
  />
</template>

<style scoped>
.dot {
  display: inline-block;
  flex: none;
  border-radius: 50%;
}
.dot-ok {
  background: var(--ok);
}
.dot-warn {
  background: var(--warn);
}
.dot-danger {
  background: var(--danger);
}
.dot-busy {
  background: var(--busy);
}
.dot-muted {
  background: var(--muted);
}
.dot-unknown {
  background: var(--unknown);
}
</style>
