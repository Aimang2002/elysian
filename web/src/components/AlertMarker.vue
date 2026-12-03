<script setup lang="ts">
// The small marker of a unit with active alerts (overview rows, SPEC-0006
// 3.7): a bell-shaped pill in the colour of its most severe alert, with the
// count when there is more than one. The word is in its title and label.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useAlertsStore } from '@/stores/alerts'

const props = defineProps<{ unit: string }>()
const { t } = useI18n()
const alerts = useAlertsStore()

const list = computed(() => alerts.byUnit.get(props.unit) ?? [])
const tone = computed(() =>
  list.value.some((a) => a.severity === 'critical')
    ? 'danger'
    : list.value.some((a) => a.severity === 'warning')
      ? 'warn'
      : 'muted',
)
const label = computed(() => t('alerts.markerTitle', { n: list.value.length }))
</script>

<template>
  <span
    v-if="list.length > 0"
    class="mark"
    :class="`mark-${tone}`"
    :title="label"
    :aria-label="label"
    role="img"
    data-alert-marker
    ><svg viewBox="0 0 16 16" width="11" height="11" class="bell" aria-hidden="true">
      <path
        d="M8 1.5a4.5 4.5 0 0 0-4.5 4.5v2.6L2 11h12l-1.5-2.4V6A4.5 4.5 0 0 0 8 1.5Zm-1.8 11a1.8 1.8 0 0 0 3.6 0Z"
        fill="currentColor"
      /></svg
    ><span v-if="list.length > 1" class="n mono">{{ list.length }}</span></span
  >
</template>

<style scoped>
.bell {
  width: 0.6875rem;
  height: 0.6875rem;
}
.mark {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 2px;
  height: 1.125rem;
  padding: 0 0.3125rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  vertical-align: middle;
}
.mark-danger {
  border-color: var(--danger-line);
  background: var(--danger-soft);
  color: var(--danger);
}
.mark-warn {
  border-color: var(--warn-line);
  background: var(--warn-soft);
  color: var(--warn);
}
.mark-muted {
  color: var(--text-3);
}
.n {
  font-size: var(--fs-mono-xs);
}
</style>
