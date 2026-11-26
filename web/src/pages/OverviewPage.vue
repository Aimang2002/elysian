<script setup lang="ts">
// The one-glance page: what should run but does not is pinned on top;
// healthy units stay quiet.
import { NAlert, NButton, NCollapse, NCollapseItem, NIcon, NModal, NSpace, NTag, useMessage } from 'naive-ui'
import { CheckmarkCircle, ChevronDownOutline, ChevronForwardOutline } from '@vicons/ionicons5'
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { BatchAction, BatchTargets } from '@/api/types'
import BatchDialog from '@/components/BatchDialog.vue'
import StateView from '@/components/StateView.vue'
import UnitRow from '@/components/UnitRow.vue'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { formatDuration, formatTime } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'
import { stateOf, syncLook, type StateKey } from '@/utils/status'

const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()

// Four tiles always; "不该运行却在运行", "频繁重启" and "状态未知" only
// when non-zero.
const tiles = computed<StateKey[]>(() => [
  'ok',
  'drifted',
  ...(store.counts.should_stop > 0 ? (['should_stop'] as const) : []),
  ...(store.counts.flapping > 0 ? (['flapping'] as const) : []),
  'held',
  'converging',
  ...(store.counts.unknown > 0 ? (['unknown'] as const) : []),
])

// A provider that cannot be reached (the Docker daemon) gets one banner
// with the cause and the number of units whose state is therefore
// unknown; the units are collapsed under it, not listed as problems.
const unreachable = computed(() =>
  store.unobservable.map((g) => ({
    provider: g.provider,
    text: statusReasonText(g.units[0]!.status, t, te),
    units: g.units,
  })),
)

const startable = computed(() =>
  store.problems.filter(
    (u) => u.status.sync === 'drifted' && u.capabilities.includes('start') && u.status.phase !== 'running',
  ),
)

// --- boot summary: in progress, all ready, or some not ready -------------

const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const bootView = computed(() => {
  const b = store.boot
  if (!b) return null
  const started = t('overview.bootStarted', { time: formatTime(b.started_at) })
  if (!b.settled_at) {
    const p = b.progress ?? { ready: 0, total: b.units?.length ?? 0 }
    return {
      kind: 'progress',
      started,
      text: t('bootRec.inProgress', { ready: p.ready ?? 0, total: p.total ?? 0 }),
    }
  }
  const sum = b.summary
  if (!sum || sum.total === 0) {
    const up = (now.value - new Date(b.started_at).getTime()) / 1000
    return { kind: 'quiet', started, text: t('overview.bootUptime', { duration: formatDuration(up) }) }
  }
  if (sum.not_ready > 0) {
    return { kind: 'bad', started, text: t('bootRec.notReady', { count: sum.not_ready }) }
  }
  return {
    kind: 'ok',
    started,
    text: t('bootRec.allReady', { total: sum.total, duration: formatDuration(sum.duration_seconds) }),
  }
})

const simulating = ref(false)
const askSimulate = ref(false)
async function simulate(): Promise<void> {
  simulating.value = true
  try {
    await api.simulateBoot()
    askSimulate.value = false
    message.success(t('bootRec.simulateStarted'))
    void store.refreshOverview()
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    simulating.value = false
  }
}

// --- batch operations (start-all and per group) ---------------------------

const batch = ref<{ action: BatchAction; targets: BatchTargets; title?: string } | null>(null)
function startAll(): void {
  batch.value = { action: 'start', targets: { ids: startable.value.map((u) => u.id) } }
}
function groupAction(action: BatchAction, g: { name: string; units: { id: string }[] }): void {
  // Units without a group have no group name to select by.
  const targets = g.name ? { group: g.name } : { ids: g.units.map((u) => u.id) }
  batch.value = { action, targets, title: `${t(`groups.${action}Group`)} · ${groupLabel(g)}` }
}
function groupLabel(g: { name: string; title?: string }): string {
  return g.title || g.name || t('common.ungrouped')
}

// Collapsed groups are remembered in this browser only.
const COLLAPSE_KEY = 'ops.collapsedGroups'
function loadCollapsed(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(COLLAPSE_KEY) ?? '[]') as unknown
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}
const collapsed = ref(new Set(loadCollapsed()))
function toggle(name: string): void {
  const next = new Set(collapsed.value)
  if (next.has(name)) next.delete(name)
  else next.add(name)
  collapsed.value = next
  try {
    localStorage.setItem(COLLAPSE_KEY, JSON.stringify([...next]))
  } catch {
    // Storage may be unavailable (private mode); collapsing still works.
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

      <section class="tiles" :class="{ stale: store.stale }" :style="{ '--tiles': tiles.length }">
        <RouterLink
          v-for="s in tiles"
          :key="s"
          :to="{ name: 'units', query: { sync: s } }"
          class="tile"
          :class="[`tile-${s}`, { hot: s === 'drifted' && store.counts.drifted > 0 }]"
          :data-tile="s"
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

      <NAlert
        v-for="g in unreachable"
        :key="g.provider"
        type="warning"
        class="block"
        :show-icon="true"
        :data-provider-unreachable="g.provider"
      >
        <div>{{ g.text }}</div>
        <div class="tone-muted">{{ t('overview.unknownUnits', { count: g.units.length }) }}</div>
        <NCollapse class="unknown-list">
          <NCollapseItem :title="t('overview.showUnits')" name="units">
            <div class="chips">
              <RouterLink v-for="u in g.units" :key="u.id" :to="unitRoute(u.id)" class="chip">{{
                u.unit.metadata.title || u.unit.metadata.name
              }}</RouterLink>
            </div>
          </NCollapseItem>
        </NCollapse>
      </NAlert>

      <NAlert v-if="store.specProblems.length" type="error" class="block" :show-icon="true">
        {{ t('overview.specProblems', { count: store.specProblems.length }) }}
        <ul class="problems mono">
          <li v-for="p in store.specProblems" :key="p.file">
            {{ p.file }}: {{ p.errors[0]?.field }} {{ p.errors[0]?.message }}
          </li>
        </ul>
      </NAlert>

      <div
        v-if="bootView"
        class="boot"
        :class="`boot-${bootView.kind}`"
        data-boot-summary
        :data-boot-kind="bootView.kind"
      >
        <span class="tone-muted">{{ t('overview.boot') }} · {{ bootView.started }} ·</span>
        <RouterLink
          v-if="bootView.kind !== 'quiet' && store.boot"
          :to="{ name: 'boot', params: { id: store.boot.id } }"
          class="boot-text"
          >{{ bootView.text }}</RouterLink
        >
        <span v-else class="tone-muted">{{ bootView.text }}</span>
        <span v-if="bootView.kind === 'bad'" class="tone-muted hint">{{ t('bootRec.notReadyHint') }}</span>
        <NButton v-if="store.devMode" size="tiny" quaternary data-simulate-boot @click="askSimulate = true">{{
          t('bootRec.simulate')
        }}</NButton>
      </div>

      <section class="block">
        <div class="section-head">
          <h2>{{ t('overview.attention') }}</h2>
          <NButton v-if="startable.length > 0" data-start-all type="primary" size="small" @click="startAll">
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
          <div
            v-for="g in store.groups"
            :key="g.name"
            class="group"
            :class="{ abnormal: g.abnormal > 0 }"
            :data-group-card="g.name"
          >
            <div class="group-head">
              <button
                type="button"
                class="group-toggle"
                :aria-expanded="!collapsed.has(g.name)"
                :title="collapsed.has(g.name) ? t('groups.expand') : t('groups.collapse')"
                :data-group-toggle="g.name"
                @click="toggle(g.name)"
              >
                <NIcon
                  :component="collapsed.has(g.name) ? ChevronForwardOutline : ChevronDownOutline"
                  :size="14"
                />
                <span class="group-name">{{ groupLabel(g) }}</span>
              </button>
              <NTag v-if="!g.defined && g.name" size="tiny" :bordered="false">{{
                t('groups.undefined')
              }}</NTag>
              <span class="spacer" />
              <span v-if="g.abnormal > 0" class="tone-danger abnormal-count" :data-group-abnormal="g.name">{{
                t('groups.abnormal', { count: g.abnormal })
              }}</span>
              <span class="tone-muted">{{
                t('overview.healthyCount', {
                  count: g.units.filter((u) => stateOf(u.status) === 'ok').length,
                })
              }}</span>
            </div>
            <div v-if="!collapsed.has(g.name) && g.units.length" class="group-actions">
              <NButton size="tiny" :data-group-action="`start:${g.name}`" @click="groupAction('start', g)">{{
                t('groups.startGroup')
              }}</NButton>
              <NButton size="tiny" :data-group-action="`stop:${g.name}`" @click="groupAction('stop', g)">{{
                t('groups.stopGroup')
              }}</NButton>
              <NButton
                size="tiny"
                :data-group-action="`restart:${g.name}`"
                @click="groupAction('restart', g)"
                >{{ t('groups.restartGroup') }}</NButton
              >
            </div>
            <div v-if="!collapsed.has(g.name)" class="chips">
              <RouterLink
                v-for="u in g.units"
                :key="u.id"
                :to="unitRoute(u.id)"
                class="chip"
                :class="`chip-${stateOf(u.status)}`"
                :title="t(`sync.${stateOf(u.status)}`)"
                :data-chip-state="stateOf(u.status)"
              >
                <NIcon
                  :component="syncLook[stateOf(u.status)].icon"
                  :size="14"
                  :class="`tone-${syncLook[stateOf(u.status)].tone}`"
                  aria-hidden="true"
                />
                <span>{{ u.unit.metadata.title || u.unit.metadata.name }}</span>
                <span
                  v-if="stateOf(u.status) !== 'ok'"
                  class="chip-state"
                  :class="`tone-${syncLook[stateOf(u.status)].tone}`"
                  >{{ t(`sync.${stateOf(u.status)}`) }}</span
                >
                <span
                  v-if="u.status.flapping && stateOf(u.status) !== 'flapping'"
                  class="chip-state tone-warn"
                  data-chip-flapping
                  >{{ t('flapping.short') }}</span
                >
              </RouterLink>
            </div>
          </div>
        </div>
      </section>
    </StateView>

    <BatchDialog
      v-if="batch"
      :show="batch !== null"
      :action="batch.action"
      :targets="batch.targets"
      :title="batch.title"
      @update:show="(v: boolean) => !v && (batch = null)"
    />

    <NModal
      :show="askSimulate"
      preset="card"
      :title="t('bootRec.simulate')"
      style="max-width: 460px"
      @update:show="(v: boolean) => (askSimulate = v)"
    >
      <p data-simulate-dialog>{{ t('bootRec.simulateConfirm') }}</p>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="askSimulate = false">{{ t('common.cancel') }}</NButton>
          <NButton type="warning" :loading="simulating" data-simulate-confirm @click="simulate">{{
            t('bootRec.simulate')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>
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
  grid-template-columns: repeat(var(--tiles, 4), minmax(0, 1fr));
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
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  margin: 0 0 16px;
}
.boot-bad {
  padding: 8px 12px;
  border-radius: 8px;
  border: 1px solid var(--ops-danger);
  background: var(--ops-danger-bg);
}
.boot-bad .boot-text {
  color: var(--ops-danger);
  font-weight: 700;
  font-size: 14px;
}
.boot-progress .boot-text {
  font-weight: 600;
}
.boot .hint {
  font-size: 12px;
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
.group.abnormal {
  border-color: var(--ops-danger);
}
.group-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  margin-bottom: 8px;
}
.group-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 0;
  border: none;
  background: none;
  color: inherit;
  font: inherit;
  cursor: pointer;
}
.spacer {
  flex: 1;
}
.abnormal-count {
  font-weight: 600;
}
.group-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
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
