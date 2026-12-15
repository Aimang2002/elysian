<script setup lang="ts">
// A small round status marker. Colour is never the only signal: the state
// word always sits next to it. Warn and danger breathe (SPEC-0021): what
// moves is what needs a look; still under prefers-reduced-motion.
import type { Tone } from '@/status/present'
import { remOf } from '@/utils/rem'

/** `size` is in the old pixel units (16 = 1rem); the dot is sized in rem. */
withDefaults(defineProps<{ tone: Tone; size?: number }>(), { size: 6 })
</script>

<template>
  <span
    class="dot"
    :class="[`dot-${tone}`, { breathe: tone === 'warn' || tone === 'danger' }]"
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
.breathe {
  animation: dot-breathe 2.4s ease-in-out infinite;
}
@keyframes dot-breathe {
  0%,
  100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.8);
  }
}
@media (prefers-reduced-motion: reduce) {
  .breathe {
    animation: none;
  }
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
