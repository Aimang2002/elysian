<script setup lang="ts">
// The small monospace upper-case label: `REALM · ATTENTION`, `DOCKER`,
// `METRICS · 资源`. Letter-spaced; Chinese text in it is not.
withDefaults(defineProps<{ tone?: 'accent' | 'ok' | 'warn' | 'danger' | 'muted'; small?: boolean }>(), {
  tone: 'accent',
})
</script>

<template>
  <span class="eyebrow" :class="[`eyebrow-${tone}`, { small }]"><slot /></span>
</template>

<style scoped>
.eyebrow {
  font-family: var(--font-mono);
  font-size: var(--fs-eyebrow);
  letter-spacing: 0.2em;
  text-transform: uppercase;
  line-height: 1.4;
  white-space: nowrap;
}
.small {
  font-size: var(--fs-mono-xs);
}
.eyebrow-accent {
  color: var(--accent);
}
.eyebrow-ok {
  color: var(--ok);
}
.eyebrow-warn {
  color: var(--warn);
}
.eyebrow-danger {
  color: var(--danger);
}
.eyebrow-muted {
  color: var(--text-3);
}
</style>
