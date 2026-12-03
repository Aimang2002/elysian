<script setup lang="ts">
// The three-line head of every page: where we are, the title, a one-line
// summary (design guide section 4). Actions go on the right.
defineProps<{ crumb?: string; title: string; summary?: string }>()
</script>

<template>
  <div class="pagehead">
    <div class="text">
      <span v-if="crumb" class="crumb">{{ crumb }}</span>
      <span v-if="$slots.aside" class="title-row"
        ><h1 class="title">{{ title }}</h1>
        <slot name="aside"
      /></span>
      <h1 v-else class="title">{{ title }}</h1>
      <span v-if="summary || $slots.summary" class="summary"
        ><slot name="summary">{{ summary }}</slot></span
      >
    </div>
    <div v-if="$slots.actions" class="actions"><slot name="actions" /></div>
  </div>
</template>

<style scoped>
.pagehead {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: 1rem;
}
.text {
  display: flex;
  flex: 1 1 17.5rem;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
}
.title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.75rem;
}
.crumb {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.title {
  margin: 0;
  font-size: var(--fs-lg);
  font-weight: 600;
  line-height: 1.35;
}
.summary {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.actions {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
}
@media (max-width: 47.9375em) {
  /* On a phone the actions may not be wider than the page: let them shrink
     and wrap instead of keeping their content width (SPEC-0009 review). */
  .actions {
    flex: 0 1 auto;
    min-width: 0;
    max-width: 100%;
  }
  .text {
    gap: 2px;
  }
  .summary {
    font-size: var(--fs-xs);
  }
}
</style>
