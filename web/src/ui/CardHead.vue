<script setup lang="ts">
// The header of a card: monospace code, title and a summary or actions on
// the right (design guide section 4). `tone` tints the band for the
// attention card; `compact` is the 48px variant, the default 52px.
import Eyebrow from './Eyebrow.vue'

withDefaults(
  defineProps<{
    code?: string
    title: string
    titleId?: string
    tone?: 'default' | 'warn' | 'danger'
    compact?: boolean
    /** On a phone the right side goes on a row of its own under the title. */
    stack?: boolean
  }>(),
  { code: undefined, titleId: undefined, tone: 'default' },
)
</script>

<template>
  <header class="head" :class="[`head-${tone}`, { compact, stack }]">
    <Eyebrow v-if="code" small class="code">{{ code }}</Eyebrow>
    <h2 :id="titleId" class="title">{{ title }}</h2>
    <div class="right"><slot /></div>
  </header>
</template>

<style scoped>
.head {
  display: flex;
  align-items: center;
  gap: 0.75rem;
  min-height: 3.25rem;
  padding: 0 1.25rem;
  border-bottom: 1px solid var(--line);
}
.compact {
  min-height: 3rem;
}
.head-warn {
  background: var(--warn-soft);
}
.head-danger {
  background: var(--danger-soft);
}
.title {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 600;
  line-height: 1.4;
  white-space: nowrap;
}
.right {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  margin-left: auto;
  min-width: 0;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .stack {
    flex-wrap: wrap;
    padding-bottom: 0.625rem;
    padding-top: 0.625rem;
  }
  .stack .right {
    flex: 1 1 100%;
    margin-left: 0;
    justify-content: space-between;
  }
  .head {
    min-height: 2.875rem;
    padding: 0 1rem;
  }
  .compact {
    min-height: 2.625rem;
  }
}
</style>
