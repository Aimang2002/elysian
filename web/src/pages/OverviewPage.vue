<script setup lang="ts">
// The one-glance page: what should run but does not is pinned on top;
// healthy units stay quiet.
import { NAlert, NButton, NIcon, useMessage } from 'naive-ui'
import { CheckmarkCircle } from '@vicons/ionicons5'
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { Sync } from '@/api/types'
import StateView from '@/components/StateView.vue'
import UnitRow from '@/components/UnitRow.vue'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { formatDuration, formatTime } from '@/utils/format'
import { syncLook } from '@/utils/status'

const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()
const starting = ref(false)

const tiles: Sync[] = ['ok', 'drifted', 'held', 'converging']

const startable = computed(() =>
  store.problems.filter(
    (u) => u.status.sync === 'drifted' && u.capabilities.includes('start') && u.status.phase !== 'running',
  ),
)

// The boot line must never mislead: counts only when the boot session
// tracked units (units registered after the boot are not part of it);
// otherwise just when the machine booted and how long it has been up.
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const bootText = computed(() => {
  const b = store.boot
  if (!b) return ''
  const units = b.units ?? []
  if (units.length === 0) {
    const up = (now.value - new Date(b.started_at).getTime()) / 1000
    return t('overview.bootUptime', { duration: formatDuration(up) })
  }
  const ready = units.filter((u) => u.outcome === 'ready').length
  const failed = units.filter((u) => u.outcome === 'failed').length
  const pending = units.filter((u) => u.outcome === 'pending').length
  if (b.settled_at) {
    const secs = (new Date(b.settled_at).getTime() - new Date(b.started_at).getTime()) / 1000
    return failed > 0
      ? t('overview.bootSettledFailed', { ready, failed, duration: formatDuration(secs) })
      : t('overview.bootSettled', { ready, duration: formatDuration(secs) })
  }
  return t('overview.bootPending', { ready, pending })
})

async function startAll(): Promise<void> {
  starting.value = true
  try {
    await api.batch(
      'start',
      startable.value.map((u) => u.id),
    )
    message.success(t('action.startProblemsDone'))
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else message.error(errorMessage(e, t, te))
  } finally {
    starting.value = false
  }
}
</script>

<template>
  <div class="page">
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.counts.total === 0"
      :empty-text="t('overview.noUnits')"
      @retry="store.resync()"
    >
      <template #empty-extra>
        <span class="tone-muted">{{ t('overview.noUnitsHint') }}</span>
      </template>

      <NAlert v-if="store.outage" type="warning" class="block" :show-icon="true">{{
        t('conn.staleBanner')
      }}</NAlert>

      <section class="tiles" :class="{ stale: store.stale }">
        <RouterLink
          v-for="s in tiles"
          :key="s"
          :to="{ name: 'units', query: { sync: s } }"
          class="tile"
          :class="[`tile-${s}`, { hot: s === 'drifted' && store.counts.drifted > 0 }]"
        >
          <NIcon
            :component="syncLook[s].icon"
            :size="22"
            :class="`tone-${syncLook[s].tone}`"
            aria-hidden="true"
          />
          <span class="num">{{ store.counts[s] }}</span>
          <span class="label">{{ t(`sync.${s}`) }}</span>
        </RouterLink>
      </section>

      <NAlert v-if="store.specProblems.length" type="error" class="block" :show-icon="true">
        {{ t('overview.specProblems', { count: store.specProblems.length }) }}
        <ul class="problems mono">
          <li v-for="p in store.specProblems" :key="p.file">
            {{ p.file }}: {{ p.errors[0]?.field }} {{ p.errors[0]?.message }}
          </li>
        </ul>
      </NAlert>

      <p v-if="store.boot" class="boot tone-muted">
        {{ t('overview.boot') }} ·
        {{ t('overview.bootStarted', { time: formatTime(store.boot.started_at) }) }} · {{ bootText }}
      </p>

      <section class="block">
        <div class="section-head">
          <h2>{{ t('overview.attention') }}</h2>
          <NButton
            v-if="startable.length > 0"
            data-start-all
            type="primary"
            size="small"
            :loading="starting"
            @click="startAll"
          >
            {{ t('action.startProblems', { count: startable.length }) }}
          </NButton>
        </div>
        <p v-if="store.problems.length === 0" class="calm">
          <NIcon :component="CheckmarkCircle" class="tone-ok" :size="18" aria-hidden="true" />
          {{ t('overview.attentionEmpty') }}
        </p>
        <div v-else class="rows" :class="{ stale: store.stale }">
          <UnitRow v-for="u in store.problems" :key="u.id" :unit="u" actions />
        </div>
      </section>

      <section class="block">
        <h2>{{ t('overview.groups') }}</h2>
        <div class="groups" :class="{ stale: store.stale }">
          <div v-for="g in store.groups" :key="g.name" class="group">
            <div class="group-head">
              <span class="group-name">{{ g.name || t('common.ungrouped') }}</span>
              <span class="tone-muted">{{
                t('overview.healthyCount', { count: g.units.filter((u) => u.status.sync === 'ok').length })
              }}</span>
            </div>
            <div class="chips">
              <RouterLink
                v-for="u in g.units"
                :key="u.id"
                :to="unitRoute(u.id)"
                class="chip"
                :class="`chip-${u.status.sync}`"
                :title="t(`sync.${u.status.sync}`)"
              >
                <NIcon
                  :component="syncLook[u.status.sync].icon"
                  :size="14"
                  :class="`tone-${syncLook[u.status.sync].tone}`"
                  aria-hidden="true"
                />
                <span>{{ u.unit.metadata.title || u.unit.metadata.name }}</span>
                <span
                  v-if="u.status.sync !== 'ok'"
                  class="chip-state"
                  :class="`tone-${syncLook[u.status.sync].tone}`"
                  >{{ t(`sync.${u.status.sync}`) }}</span
                >
              </RouterLink>
            </div>
          </div>
        </div>
      </section>
    </StateView>
  </div>
</template>

<style scoped>
.block {
  margin-bottom: 20px;
}
h2 {
  font-size: 16px;
  margin: 0 0 10px;
}
.tiles {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
  margin-bottom: 16px;
}
.tile {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 14px;
  border-radius: 10px;
  background: var(--ops-surface);
  border: 1px solid var(--ops-border);
  color: inherit;
  text-decoration: none;
}
.tile .num {
  font-size: 26px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.tile .label {
  color: var(--ops-muted);
  font-size: 13px;
}
.tile.hot {
  border: 2px solid var(--ops-danger);
  background: var(--ops-danger-bg);
}
.tile.hot .label {
  color: var(--ops-danger);
  font-weight: 600;
}
.stale {
  opacity: 0.6;
}
.boot {
  font-size: 13px;
  margin: 0 0 16px;
}
.problems {
  margin: 6px 0 0;
  padding-left: 18px;
  font-size: 12px;
}
.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.calm {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ops-muted);
}
.rows {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.groups {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 12px;
}
.group {
  padding: 12px;
  border-radius: 10px;
  background: var(--ops-surface);
  border: 1px solid var(--ops-border);
}
.group-head {
  display: flex;
  justify-content: space-between;
  font-size: 13px;
  margin-bottom: 8px;
}
.group-name {
  font-weight: 600;
}
.chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--ops-border);
  font-size: 12.5px;
  color: var(--ops-muted);
  text-decoration: none;
}
.chip-drifted {
  border-color: var(--ops-danger);
  color: var(--ops-text);
  font-weight: 600;
}
.chip-held,
.chip-converging {
  color: var(--ops-text);
}
.chip-state {
  font-size: 11.5px;
}
@media (max-width: 640px) {
  .tiles {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
