<script setup lang="ts">
// One boot: every tracked unit with when it was started and became ready,
// or why not; units that did not come up are listed first.
import { NAlert, NButton, NCard, NCollapse, NCollapseItem, NTag } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { BootSession, BootUnit } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'
import { bootReasonText, offsetSeconds, orderedBootUnits } from '@/utils/boot'
import { formatDuration, formatTime } from '@/utils/format'

const props = defineProps<{ id: string }>()
const { t, te } = useI18n()
const units = useUnitsStore()
const boot = ref<BootSession | null>(null)
const loading = ref(true)
const error = ref<unknown>(null)

async function load(): Promise<void> {
  try {
    boot.value = await api.getBoot(props.id)
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}

const rows = computed(() => (boot.value ? orderedBootUnits(boot.value) : []))
// The time axis: until settling, or the latest ready time while running.
const span = computed(() => {
  const b = boot.value
  if (!b) return 1
  if (b.summary) return Math.max(b.summary.duration_seconds, 1)
  return Math.max(1, ...rows.value.map((u) => offsetSeconds(b, u.ready_at ?? u.started_at) ?? 0))
})
function bar(u: BootUnit): { left: string; width: string } | null {
  const b = boot.value
  if (!b) return null
  const s = offsetSeconds(b, u.started_at)
  const r = offsetSeconds(b, u.ready_at)
  if (s === null && r === null) return null
  const from = s ?? r ?? 0
  const to = r ?? span.value
  return { left: `${(from / span.value) * 100}%`, width: `${Math.max(((to - from) / span.value) * 100, 1)}%` }
}
function started(u: BootUnit): string {
  if (u.started_at || !u.skip_code) return off(u.started_at)
  const key = `bootRec.notStarted.${u.skip_code}`
  return te(key) ? t(key) : u.skip_code
}
function off(at?: string): string {
  const b = boot.value
  const s = b ? offsetSeconds(b, at) : null
  return s === null ? '—' : t('bootRec.offset', { duration: formatDuration(s) })
}
function unitName(id: string): string {
  return units.units[id]?.unit.metadata.title || id.split('/').pop() || id
}
const outcomeType = { pending: 'info', ready: 'success', failed: 'error' } as const

// Live while the session is in progress.
let stop: (() => void) | null = null
onMounted(() => {
  void load()
  stop = units.onEvent((ev) => {
    if (ev.type.startsWith('boot.') && (ev.data as Record<string, unknown> | undefined)?.boot_id === props.id)
      void load()
  })
})
watch(() => props.id, load)
onBeforeUnmount(() => stop?.())
</script>

<template>
  <div class="page">
    <RouterLink :to="{ name: 'boots' }">
      <NButton size="small" quaternary>{{ t('bootRec.back') }}</NButton>
    </RouterLink>
    <StateView :loading="loading && !boot" :error="!boot ? error : null" @retry="load">
      <template v-if="boot">
        <h1 class="title">
          {{ t('bootRec.detailTitle', { time: formatTime(boot.started_at) }) }}
          <NTag v-if="boot.simulated" size="small" :bordered="false">{{ t('bootRec.simulated') }}</NTag>
        </h1>
        <NAlert
          v-if="boot.summary && boot.summary.not_ready > 0"
          type="error"
          :show-icon="true"
          class="block"
          data-boot-verdict="bad"
          >{{ t('bootRec.notReady', { count: boot.summary.not_ready }) }}</NAlert
        >
        <NAlert
          v-else-if="boot.summary"
          type="success"
          :show-icon="true"
          class="block"
          data-boot-verdict="ok"
          >{{
            boot.summary.total === 0
              ? t('bootRec.noUnits')
              : t('bootRec.allReady', {
                  total: boot.summary.total,
                  duration: formatDuration(boot.summary.duration_seconds),
                })
          }}</NAlert
        >
        <NAlert v-else type="info" :show-icon="true" class="block" data-boot-verdict="progress">{{
          t('bootRec.inProgress', { ready: boot.progress?.ready ?? 0, total: boot.progress?.total ?? 0 })
        }}</NAlert>
        <p v-if="boot.job_ids?.length" class="tone-muted jobs">
          {{ t('bootRec.jobsLabel') }}
          <RouterLink
            v-for="j in boot.job_ids"
            :key="j"
            :to="{ name: 'job', params: { id: j } }"
            class="mono job"
            >{{ j }}</RouterLink
          >
        </p>
        <NCard size="small">
          <div v-for="u in rows" :key="u.unit" class="row" :data-boot-unit="u.unit" :data-outcome="u.outcome">
            <div class="head">
              <NTag size="small" :type="outcomeType[u.outcome]" :bordered="false">{{
                t(`bootRec.outcome.${u.outcome}`)
              }}</NTag>
              <RouterLink :to="unitRoute(u.unit)" class="name">{{ unitName(u.unit) }}</RouterLink>
              <span class="tone-muted times">{{
                t('bootRec.times', { started: started(u), ready: off(u.ready_at) })
              }}</span>
            </div>
            <div class="track" aria-hidden="true">
              <div v-if="bar(u)" class="bar" :class="`bar-${u.outcome}`" :style="bar(u)!" />
            </div>
            <div v-if="u.reason_code" class="tone-danger reason" data-boot-reason>
              {{ bootReasonText(u, t, te) }}
            </div>
            <NCollapse v-if="u.reason_params?.detail" class="technical" :data-boot-technical="u.unit">
              <NCollapseItem :title="t('detail.facts.technical')" name="t">
                <pre class="mono tech-text">{{ u.reason_params.detail }}</pre>
              </NCollapseItem>
            </NCollapse>
          </div>
        </NCard>
      </template>
    </StateView>
  </div>
</template>

<style scoped>
.technical {
  margin-top: 4px;
}
.tech-text {
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 12px;
  margin: 0;
}
.title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 18px;
  margin: 8px 0 12px;
}
.block {
  margin-bottom: 12px;
}
.jobs {
  font-size: 13px;
}
.job {
  margin-right: 8px;
}
.row {
  padding: 8px 0;
  border-bottom: 1px solid var(--ops-border);
}
.row:last-child {
  border-bottom: none;
}
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.name {
  font-weight: 600;
}
.times {
  font-size: 12.5px;
  margin-left: auto;
  white-space: nowrap;
}
.track {
  position: relative;
  height: 6px;
  margin-top: 6px;
  border-radius: 3px;
  background: var(--ops-bg);
}
.bar {
  position: absolute;
  top: 0;
  bottom: 0;
  border-radius: 3px;
}
.bar-ready {
  background: var(--ops-ok);
}
.bar-pending {
  background: var(--ops-info);
}
.bar-failed {
  background: var(--ops-danger);
}
.reason {
  font-size: 12.5px;
  margin-top: 4px;
}
</style>
