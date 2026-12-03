<script setup lang="ts">
import { NTimeline, NTimelineItem } from 'naive-ui'
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { OpsEvent } from '@/api/types'
import NewRecords from '@/components/NewRecords.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePager } from '@/composables/usePager'
import { useTimelineStore } from '@/stores/timeline'
import { formatTime } from '@/utils/format'
import { jobActionLabel, statusReasonText } from '@/utils/messages'

const props = defineProps<{ unitId: string }>()
const store = useTimelineStore()
const { t, te } = useI18n()
const tl = computed(() => store.byUnit[props.unitId])

type ItemType = 'default' | 'success' | 'info' | 'warning' | 'error'

function label(map: string, v: unknown): string {
  const key = `${map}.${String(v)}`
  return te(key) ? t(key) : String(v ?? '')
}

/** The localised name of an event type (never the raw type). */
function typeLabel(type: string): string {
  const key = `eventTypes.${type.replace(/\./g, '_')}`
  return te(key) ? t(key) : t('eventTypes.unit_status_changed')
}

const transitions = new Set(['unit.phase_changed', 'unit.health_changed', 'unit.sync_changed'])

/** Transitions whose from and to are equal carry nothing to show. */
function shown(ev: OpsEvent): boolean {
  const d = (ev.data ?? {}) as Record<string, unknown>
  return !(transitions.has(ev.type) && d.from === d.to)
}

function describe(ev: OpsEvent): { text: string; type: ItemType } {
  const d = (ev.data ?? {}) as Record<string, unknown>
  switch (ev.type) {
    case 'unit.phase_changed': {
      const to = String(d.to)
      const type: ItemType =
        to === 'running' ? 'success' : to === 'failed' ? 'error' : to === 'backoff' ? 'warning' : 'default'
      return { text: t('events.phase', { from: label('phase', d.from), to: label('phase', d.to) }), type }
    }
    case 'unit.health_changed':
      return {
        text: t('events.health', { from: label('health', d.from), to: label('health', d.to) }),
        type: d.to === 'unhealthy' ? 'error' : 'info',
      }
    case 'unit.sync_changed':
      return {
        text: t('events.sync', { from: label('sync', d.from), to: label('sync', d.to) }),
        type: d.to === 'drifted' ? 'error' : 'info',
      }
    case 'unit.spec_changed':
      return { text: label('events.spec', d.change), type: 'info' }
    case 'unit.status_changed': {
      if (typeof d.flapping === 'boolean')
        return {
          text: t(d.flapping ? 'events.flappingOn' : 'events.flappingOff'),
          type: d.flapping ? 'warning' : 'info',
        }
      if (typeof d.reason_code === 'string' && d.reason_code !== '')
        return {
          text: t('events.reasonSet', { reason: statusReasonText({ reason_code: d.reason_code }, t, te) }),
          type: 'warning',
        }
      if (d.boot_mismatch === true) return { text: t('events.bootMismatch'), type: 'warning' }
      return { text: t('events.reasonCleared'), type: 'info' }
    }
    case 'job.updated': {
      const step = (d.step ?? {}) as Record<string, unknown>
      return {
        text: t('events.step', {
          action: jobActionLabel(String(d.action ?? ''), t, te),
          state: label('jobs.stepStates', step.state),
        }),
        type: step.state === 'failed' ? 'error' : 'default',
      }
    }
    default:
      return { text: typeLabel(ev.type), type: 'default' }
  }
}

const items = computed(() => (tl.value?.items ?? []).filter(shown))

const { page, size, offset, go, setSize, clamp } = usePager('events')
watch(
  [() => props.unitId, offset, size],
  async ([id, o, s]) => {
    await store.load(id, o, s)
    clamp(store.byUnit[id]?.total ?? 0)
  },
  { immediate: true },
)
</script>

<template>
  <StateView
    :loading="!tl || (tl.loading && tl.items.length === 0)"
    :error="tl?.error"
    :empty="tl && items.length === 0"
    :empty-text="t('events.empty')"
    @retry="store.load(unitId, offset, size)"
  >
    <NewRecords v-if="tl" :count="tl.newCount" class="new" @first="go(1)" />
    <NTimeline v-if="tl">
      <NTimelineItem
        v-for="ev in items"
        :key="ev.id"
        :type="describe(ev).type"
        :title="describe(ev).text"
        :time="formatTime(ev.time)"
        :content="ev.actor ? t('events.by', { actor: ev.actor }) : undefined"
        :data-event-type="ev.type"
      />
    </NTimeline>
    <Pager v-if="tl" :total="tl.total" :page="page" :size="size" @go="go" @size="setSize" />
  </StateView>
</template>
