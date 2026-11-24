<script setup lang="ts">
import { NButton, NTimeline, NTimelineItem } from 'naive-ui'
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'

import type { OpsEvent } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useTimelineStore } from '@/stores/timeline'
import { formatTime } from '@/utils/format'

const props = defineProps<{ unitId: string }>()
const store = useTimelineStore()
const { t, te } = useI18n()
const tl = computed(() => store.byUnit[props.unitId])

type ItemType = 'default' | 'success' | 'info' | 'warning' | 'error'

function label(map: string, v: unknown): string {
  const key = `${map}.${String(v)}`
  return te(key) ? t(key) : String(v ?? '')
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
    default:
      return { text: ev.type, type: 'default' }
  }
}

onMounted(() => void store.load(props.unitId))
</script>

<template>
  <StateView
    :loading="!tl || (tl.loading && tl.items.length === 0)"
    :error="tl?.error"
    :empty="tl && tl.items.length === 0"
    :empty-text="t('events.empty')"
    @retry="store.load(unitId)"
  >
    <NTimeline v-if="tl">
      <NTimelineItem
        v-for="ev in tl.items"
        :key="ev.id"
        :type="describe(ev).type"
        :title="describe(ev).text"
        :time="formatTime(ev.time)"
        :content="ev.actor ? t('events.by', { actor: ev.actor }) : undefined"
      />
    </NTimeline>
    <NButton v-if="tl?.nextCursor" size="small" @click="store.loadMore(unitId)">{{
      t('common.loadMore')
    }}</NButton>
  </StateView>
</template>
