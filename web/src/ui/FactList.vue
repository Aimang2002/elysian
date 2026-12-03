<script setup lang="ts">
// Key / value rows of a card (design guide 6.4: container facts, the facts of
// a service): a muted label, a monospace value that is cut with an ellipsis
// and shown whole in its tooltip. Anything else goes in the default slot.
export interface Fact {
  key: string
  label: string
  value: string
  /** Values are monospace unless said otherwise. */
  mono?: boolean
}

defineProps<{ rows: Fact[] }>()
</script>

<template>
  <div class="facts">
    <div v-for="r in rows" :key="r.key" class="fact">
      <span class="k">{{ r.label }}</span>
      <span class="v" :class="{ plain: r.mono === false }" :title="r.value" :data-attr="r.key"
        ><slot name="value" :row="r">{{ r.value }}</slot></span
      >
    </div>
    <slot />
  </div>
</template>

<style scoped>
.facts {
  display: flex;
  flex-direction: column;
}
.fact {
  display: grid;
  grid-template-columns: 5.25rem minmax(0, 1fr);
  gap: 0.625rem;
  padding: 0.6875rem 0;
  border-bottom: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.k {
  color: var(--text-3);
}
.v {
  overflow: hidden;
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  white-space: nowrap;
  text-overflow: ellipsis;
}
.v.plain {
  font-family: var(--font-sans);
  font-size: var(--fs-sm);
}
</style>
