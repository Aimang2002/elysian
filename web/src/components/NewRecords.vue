<script setup lang="ts">
// "有 N 条新记录，回到第 1 页查看" (SPEC-0010 3.2): on a page other than the
// first, new records do not move the page; this bar says they came and
// goes back to page 1.
import { useI18n } from 'vue-i18n'

defineProps<{ count: number }>()
const emit = defineEmits<{ first: [] }>()
const { t } = useI18n()
</script>

<template>
  <button v-if="count > 0" type="button" class="new" data-new-records @click="emit('first')">
    {{ t('pager.newRecords', { n: count }) }}
  </button>
</template>

<style scoped>
.new {
  display: block;
  width: 100%;
  padding: 0.625rem 0.875rem;
  border: 1px solid var(--accent-line);
  border-radius: var(--r-md);
  background: var(--accent-soft);
  color: var(--text);
  font: inherit;
  font-size: var(--fs-sm);
  text-align: left;
  cursor: pointer;
}
.new:hover {
  background: var(--hover);
}
</style>
