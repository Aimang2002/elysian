<script setup lang="ts">
import { NAlert, NButton, NDataTable, NInput, NSelect, NSpace, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import type { BatchAction, UnitView } from '@/api/types'
import BatchDialog from '@/components/BatchDialog.vue'
import StateView from '@/components/StateView.vue'
import StatusLine from '@/components/StatusLine.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import BootToggle from '@/components/BootToggle.vue'
import UnitActions from '@/components/UnitActions.vue'
import UnitRow from '@/components/UnitRow.vue'
import FlappingTag from '@/components/FlappingTag.vue'
import { stateOf, type StateKey } from '@/utils/status'
import { useNarrow } from '@/composables/useNarrow'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'

const store = useUnitsStore()
const route = useRoute()
const router = useRouter()
const { t, te } = useI18n()
const narrow = useNarrow()
// Below 1200px the pid and restart columns give way, so the actions stay
// fully visible at 1024px without sideways scrolling.
const compact = useNarrow('(max-width: 1199px)')
const wide = computed(() => !compact.value)

const syncs: StateKey[] = ['drifted', 'should_stop', 'flapping', 'converging', 'held', 'ok', 'unknown']
const sync = ref<StateKey | null>(
  syncs.includes(route.query.sync as StateKey) ? (route.query.sync as StateKey) : null,
)
const group = ref<string | null>(typeof route.query.group === 'string' ? route.query.group : null)
const q = ref(typeof route.query.q === 'string' ? route.query.q : '')
const provider = ref<string | null>(typeof route.query.provider === 'string' ? route.query.provider : null)

watch([sync, group, q, provider], () => {
  void router.replace({
    query: {
      sync: sync.value ?? undefined,
      group: group.value ?? undefined,
      q: q.value || undefined,
      provider: provider.value ?? undefined,
    },
  })
})
// Sources present in the unit list (process, docker, ...): data, not
// hard-coded kinds.
const providerOptions = computed(() =>
  [...new Set(store.list.map((u) => u.unit.spec.provider))]
    .sort()
    .map((p) => ({ label: providerLabel(p), value: p })),
)
function providerLabel(p: string): string {
  return te(`providerKind.${p}`) ? t(`providerKind.${p}`) : p
}

const syncOptions = computed(() => syncs.map((s) => ({ label: t(`sync.${s}`), value: s })))
const groupOptions = computed(() =>
  store.groups.map((g) => ({ label: g.name || t('common.ungrouped'), value: g.name })),
)

const rows = computed(() => {
  const text = q.value.trim().toLowerCase()
  return store.list.filter(
    (u) =>
      (!sync.value || stateOf(u.status) === sync.value) &&
      (!provider.value || u.unit.spec.provider === provider.value) &&
      (group.value === null || (u.unit.metadata.group ?? '') === group.value) &&
      (!text || `${u.unit.metadata.name} ${u.unit.metadata.title ?? ''}`.toLowerCase().includes(text)),
  )
})

// Multi-select and batch operations (wide layout).
const checked = ref<string[]>([])
const batchAction = ref<BatchAction | null>(null)
watch(rows, (list) => {
  const ids = new Set(list.map((u) => u.id))
  checked.value = checked.value.filter((id) => ids.has(id))
})

const columns = computed<DataTableColumns<UnitView>>(() => [
  { type: 'selection' },
  {
    title: t('units.name'),
    key: 'name',
    minWidth: 160,
    render: (u) =>
      h(RouterLink, { to: unitRoute(u.id), class: 'link' }, () => [
        u.unit.metadata.title || u.unit.metadata.name,
        u.unit.spec.protected
          ? h(NTag, { size: 'tiny', round: true, bordered: false, style: 'margin-left:6px' }, () =>
              t('units.protected'),
            )
          : null,
      ]),
  },
  {
    title: t('units.status'),
    key: 'sync',
    width: 150,
    render: (u) =>
      h('span', { class: 'cell-tags' }, [
        h(SyncBadge, { status: u.status }),
        h(FlappingTag, { status: u.status }),
        u.status.restart_required
          ? h(NTag, { size: 'tiny', type: 'warning', bordered: false, style: 'margin-left:4px' }, () =>
              t('restart.badge'),
            )
          : null,
        u.status.boot_mismatch
          ? h(NTag, { size: 'tiny', type: 'warning', bordered: false, 'data-mismatch-badge': u.id }, () =>
              t('docker.mismatchBadge'),
            )
          : null,
      ]),
  },
  { title: t('boot.enabled'), key: 'enabled', width: 84, render: (u) => h(BootToggle, { unit: u }) },
  {
    title: t('units.phase'),
    key: 'phase',
    minWidth: 130,
    render: (u) => h(StatusLine, { status: u.status }),
  },
  {
    title: t('units.provider'),
    key: 'provider',
    width: 76,
    render: (u: UnitView) =>
      h('span', { 'data-provider-cell': u.unit.spec.provider }, providerLabel(u.unit.spec.provider)),
  },
  {
    title: t('units.group'),
    key: 'group',
    width: 110,
    ellipsis: { tooltip: true },
    render: (u) => u.unit.metadata.group || '',
  },
  ...(wide.value
    ? [
        {
          title: t('units.pid'),
          key: 'pid',
          width: 80,
          render: (u: UnitView) => (u.status.pid ? String(u.status.pid) : ''),
        },
        {
          title: t('units.restarts'),
          key: 'restarts',
          width: 80,
          render: (u: UnitView) => String(u.status.restarts),
        },
      ]
    : []),
  // Pinned right so the buttons stay visible even when the table scrolls.
  {
    title: '',
    key: 'actions',
    width: 220,
    fixed: 'right' as const,
    render: (u: UnitView) => h(UnitActions, { unit: u }),
  },
])
</script>

<template>
  <div class="page">
    <NAlert v-if="store.outage" type="warning" class="block" :show-icon="true">{{
      t('conn.staleBanner')
    }}</NAlert>
    <NSpace class="block" :size="8" justify="space-between">
      <NSpace :size="8">
        <NSelect
          v-model:value="sync"
          :options="syncOptions"
          clearable
          :placeholder="t('units.filterSync')"
          style="width: 150px"
        />
        <NSelect
          v-model:value="provider"
          :options="providerOptions"
          clearable
          :placeholder="t('units.filterProvider')"
          style="width: 120px"
          data-provider-filter
        />
        <NSelect
          v-model:value="group"
          :options="groupOptions"
          clearable
          :placeholder="t('units.filterGroup')"
          style="width: 150px"
        />
        <NInput
          v-model:value="q"
          clearable
          :placeholder="t('units.searchPlaceholder')"
          style="width: 220px"
        />
      </NSpace>
      <RouterLink :to="{ name: 'unit-new' }">
        <NButton type="primary" size="small" data-new-unit>{{ t('edit.newUnit') }}</NButton>
      </RouterLink>
    </NSpace>
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && rows.length === 0"
      :empty-text="store.counts.total === 0 ? t('overview.noUnits') : t('units.noMatch')"
      @retry="store.resync()"
    >
      <div v-if="!narrow && checked.length" class="batchbar" data-batch-bar>
        <span>{{ t('batch.selected', { count: checked.length }) }}</span>
        <NButton size="small" data-batch-start @click="batchAction = 'start'">{{
          t('action.start')
        }}</NButton>
        <NButton size="small" data-batch-stop @click="batchAction = 'stop'">{{ t('action.stop') }}</NButton>
        <NButton size="small" data-batch-restart @click="batchAction = 'restart'">{{
          t('action.restart')
        }}</NButton>
        <NButton size="small" quaternary @click="checked = []">{{ t('batch.clear') }}</NButton>
      </div>
      <div v-if="narrow" class="rows" :class="{ stale: store.stale }">
        <UnitRow v-for="u in rows" :key="u.id" :unit="u" actions />
      </div>
      <NDataTable
        v-else
        :class="{ stale: store.stale }"
        :columns="columns"
        :data="rows"
        :row-key="(u: UnitView) => u.id"
        size="small"
        :scroll-x="wide ? 1160 : 980"
        :checked-row-keys="checked"
        @update:checked-row-keys="(keys: Array<string | number>) => (checked = keys.map(String))"
      />
    </StateView>
    <BatchDialog
      v-if="batchAction"
      :show="batchAction !== null"
      :action="batchAction"
      :targets="{ ids: checked }"
      @update:show="(v: boolean) => !v && (batchAction = null)"
    />
  </div>
</template>

<style scoped>
.block {
  margin-bottom: 12px;
}
.rows {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.stale {
  opacity: 0.6;
}
.batchbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 10px;
  padding: 6px 10px;
  border-radius: 8px;
  background: var(--ops-surface);
  border: 1px solid var(--ops-border);
}
:deep(.cell-tags) {
  display: inline-flex;
  flex-wrap: wrap;
  gap: 4px;
  white-space: nowrap;
}
:deep(th) {
  white-space: nowrap;
}
:deep(.link) {
  color: inherit;
  font-weight: 600;
  text-decoration: none;
}
</style>
