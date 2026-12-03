<script setup lang="ts">
// One alert as a line of the alert center: severity dot, what it is about
// with the rule as a chip, the reason, when it started and how long it
// lasted, its state, and why it is not notified when it is suppressed or
// silenced. The whole line opens the alert.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Alert } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import StatusDot from '@/ui/StatusDot.vue'
import { alertSeconds, alertTarget, ruleLabel, severityTone } from '@/utils/alerts'
import { formatPoint, formatSpan } from '@/utils/format'

const props = defineProps<{ alert: Alert; now: number }>()
const { t, te } = useI18n()
const units = useUnitsStore()

const tone = computed(() => (props.alert.state === 'resolved' ? 'ok' : severityTone(props.alert.severity)))
const target = computed(() => alertTarget(props.alert, units.units, t))
const reason = computed(() => props.alert.summary.split('\n')[0])
const note = computed(() => {
  const a = props.alert
  if (a.suppressed) return t(`alerts.suppressed.${a.suppressed.code}`, { unit: a.suppressed.unit ?? '' })
  if (a.silenced_by) return t('alerts.silenced')
  return ''
})
const when = computed(() =>
  props.alert.state === 'resolved'
    ? t('alerts.resolvedAt', { time: formatPoint(props.alert.resolved_at, t, props.now) })
    : t('alerts.started', { time: formatPoint(props.alert.starts_at, t, props.now) }),
)
const lasted = computed(() =>
  t('alerts.lasted', { span: formatSpan(alertSeconds(props.alert, props.now), t) }),
)
</script>

<template>
  <RouterLink
    :to="{ name: 'alert', params: { id: alert.id } }"
    class="row"
    :class="`row-${alert.state}`"
    :data-alert-row="alert.id"
    :data-severity="alert.severity"
    :data-state="alert.state"
  >
    <StatusDot :tone="tone" :size="8" class="dot" />
    <span class="text">
      <span class="line">
        <span class="title">{{ target }}</span>
        <span class="chip">{{ ruleLabel(alert.rule, t, te) }}</span>
        <span v-if="alert.unit" class="where mono">{{ alert.unit }}</span>
      </span>
      <span class="reason" :title="alert.summary">{{ reason }}</span>
      <span v-if="note" class="note" data-alert-note>{{ note }}</span>
    </span>
    <span class="side">
      <span class="state" :class="`state-${alert.state}`">{{ t(`alerts.state.${alert.state}`) }}</span>
      <span class="time">{{ when }}</span>
      <span class="time mono">{{ lasted }}</span>
    </span>
  </RouterLink>
</template>

<style scoped>
.row {
  display: grid;
  grid-template-columns: 0.625rem minmax(0, 1fr) auto;
  align-items: center;
  gap: 0.25rem 0.875rem;
  padding: 0.875rem 1.25rem;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
  transition: background var(--ease);
}
.row:hover {
  background: var(--hover);
  text-decoration: none;
}
.dot {
  justify-self: center;
}
.text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.line {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.625rem;
}
.title {
  font-weight: 600;
}
.chip {
  padding: 1px 0.5rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  font-size: var(--fs-xs);
  color: var(--text-2);
}
.where {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.reason {
  overflow: hidden;
  font-size: var(--fs-sm);
  color: var(--text-2);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.note {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 2px;
  text-align: right;
}
.state {
  font-size: var(--fs-sm);
  font-weight: 600;
}
.state-firing {
  color: var(--danger);
}
.state-acknowledged {
  color: var(--warn);
}
.state-pending {
  color: var(--text-2);
}
.state-resolved {
  color: var(--ok);
}
.time {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .row {
    grid-template-columns: 0.625rem minmax(0, 1fr);
    padding: 0.75rem 1rem;
  }
  .side {
    grid-column: 2;
    flex-direction: row;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.25rem 0.625rem;
    text-align: left;
  }
  .reason {
    white-space: normal;
  }
  .dot {
    align-self: start;
    margin-top: 0.4375rem;
  }
}
</style>
