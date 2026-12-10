<script setup lang="ts">
// The service list (design guide 6.3): filters on top, the table in a card
// (56px rows, the actions column fixed on the right with one primary action
// and a "more" menu), a batch bar while rows are selected. On a phone the
// table becomes a list of the same lines as the overview's boards, with
// the CPU curve.
import { NButton, NDataTable, NDrawer, NInput, NSelect, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import type { BatchAction, UnitView } from '@/api/types'
import BatchDialog from '@/components/BatchDialog.vue'
import BootToggle from '@/components/BootToggle.vue'
import ListRowActions from '@/components/ListRowActions.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import UnitLine from '@/components/UnitLine.vue'
import { useNarrow } from '@/composables/useNarrow'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { unitRoute } from '@/router'
import { rowMeta } from '@/status/describe'
import { present, type Group } from '@/status/present'
import { useMetaStore } from '@/stores/meta'
import { useSparklinesStore } from '@/stores/sparklines'
import { useUnitsStore } from '@/stores/units'
import Card from '@/ui/Card.vue'
import PageHead from '@/ui/PageHead.vue'
import { remPx } from '@/utils/rem'

const store = useUnitsStore()
const meta = useMetaStore()
const sparklines = useSparklinesStore()
const route = useRoute()
const router = useRouter()
const { t, te } = useI18n()
const narrow = useNarrow('(max-width: 47.9375em)')

// The status filter uses the groups of the overview readouts (`present`).
const syncs: Group[] = ['attention', 'ok', 'busy', 'held', 'unknown']
const sync = ref<Group | null>(syncs.includes(route.query.sync as Group) ? (route.query.sync as Group) : null)
const group = ref<string | null>(typeof route.query.group === 'string' ? route.query.group : null)
const q = ref(typeof route.query.q === 'string' ? route.query.q : '')
const provider = ref<string | null>(typeof route.query.provider === 'string' ? route.query.provider : null)

// The address is the source of the filters: following a link to ?sync=… while the
// list is open (a readout, back and forward) applies it.
watch(
  () => route.query,
  (query) => {
    sync.value = syncs.includes(query.sync as Group) ? (query.sync as Group) : null
    group.value = typeof query.group === 'string' ? query.group : null
    q.value = typeof query.q === 'string' ? query.q : ''
    provider.value = typeof query.provider === 'string' ? query.provider : null
  },
)
// A filter change starts at page 1 (the page size stays).
watch([sync, group, q, provider], () => {
  void router.replace({
    query: {
      sync: sync.value ?? undefined,
      group: group.value ?? undefined,
      q: q.value || undefined,
      provider: provider.value ?? undefined,
      size: route.query.size ?? undefined,
    },
  })
})

void meta.load()
// Sources present in the unit list (process, docker, ...): data, not hard-coded kinds.
const providerOptions = computed(() =>
  [...new Set(store.list.map((u) => u.unit.spec.provider))]
    .sort()
    .map((p) => ({ label: meta.displayOf(p).title, value: p })),
)
const syncOptions = computed(() => syncs.map((s) => ({ label: t(`present.group.${s}`), value: s })))
const groupOptions = computed(() =>
  store.groups.map((g) => ({ label: g.title || g.name || t('common.ungrouped'), value: g.name })),
)

// On a phone the three selects live in a sheet behind one button; the button
// says how many filters are active.
const showFilters = ref(false)
const activeFilters = computed(
  () => [sync.value, provider.value, group.value].filter((v) => v !== null).length,
)

const rows = computed(() => {
  const text = q.value.trim().toLowerCase()
  return store.list.filter(
    (u) =>
      (!sync.value || present(u).group === sync.value) &&
      (!provider.value || u.unit.spec.provider === provider.value) &&
      (group.value === null || (u.unit.metadata.group ?? '') === group.value) &&
      (!text || `${u.unit.metadata.name} ${u.unit.metadata.title ?? ''}`.toLowerCase().includes(text)),
  )
})

// The curves are only drawn on the phone: poll for them only then.
let stopPolling: (() => void) | null = null
watch(
  narrow,
  (n) => {
    stopPolling?.()
    stopPolling = n ? sparklines.watch() : null
  },
  { immediate: true },
)
onBeforeUnmount(() => stopPolling?.())
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

// Pages of the filtered list (SPEC-0010). The units store holds every unit
// and stays live, so the list is paged here, not by the API.
const { page, size, offset, go, setSize, clamp } = usePager('units')
const pageRows = computed(() => rows.value.slice(offset.value, offset.value + size.value))
watch(
  () => rows.value.length,
  (n) => {
    if (store.loaded) clamp(n)
  },
)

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
    title: t('units.status'),
    key: 'sync',
    width: remPx(10.5),
    render: (u) =>
      h('span', { class: 'cell-tags' }, [
        h(SyncBadge, { status: u.status, enabled: u.unit.spec.enabled }),
        u.status.restart_required
          ? h(NTag, { size: 'tiny', type: 'warning', bordered: false }, () => t('restart.badge'))
          : null,
        u.status.boot_mismatch
          ? h(NTag, { size: 'tiny', type: 'warning', bordered: false, 'data-mismatch-badge': u.id }, () =>
              t('docker.mismatchBadge'),
            )
          : null,
      ]),
  },
  {
    title: t('units.name'),
    key: 'name',
    minWidth: remPx(11.875),
    render: (u) =>
      h('span', { class: 'cell-name' }, [
        h(RouterLink, { to: unitRoute(u.id), class: 'link' }, () => [
          u.unit.metadata.title || u.unit.metadata.name,
          u.unit.spec.protected
            ? h(NTag, { size: 'tiny', round: true, bordered: false, style: 'margin-left:0.375rem' }, () =>
                t('units.protected'),
              )
            : null,
        ]),
        h('span', { class: 'mono sub' }, u.unit.metadata.name),
      ]),
  },
  {
    title: t('units.provider'),
    key: 'provider',
    width: remPx(5.25),
    render: (u: UnitView) =>
      h(
        'span',
        { class: 'mono code', 'data-provider-cell': u.unit.spec.provider },
        meta.displayOf(u.unit.spec.provider).code,
      ),
  },
  {
    title: t('units.group'),
    key: 'group',
    width: remPx(6.875),
    ellipsis: { tooltip: true },
    render: (u) => u.unit.metadata.group || '',
  },
  { title: t('boot.enabled'), key: 'enabled', width: remPx(5.75), render: (u) => h(BootToggle, { unit: u }) },
  {
    title: t('units.meta'),
    key: 'meta',
    minWidth: remPx(11.25),
    ellipsis: { tooltip: true },
    render: (u) => rowMeta(u, now.value, t, te),
  },
  // Pinned right so the actions stay visible even when the table scrolls.
  {
    title: '',
    key: 'actions',
    width: remPx(9.25),
    fixed: 'right' as const,
    render: (u: UnitView) => h(ListRowActions, { unit: u }),
  },
])
</script>

<template>
  <div class="list">
    <PageHead
      :crumb="navCrumb(t, 'units')"
      :title="t('units.title')"
      :summary="t('units.count', { count: rows.length })"
    >
      <template #actions>
        <!-- Groups are defined in the settings; this opens the form there. -->
        <RouterLink :to="{ name: 'settings', query: { group: 'new' } }">
          <NButton data-new-group>{{ t('groups.create') }}</NButton>
        </RouterLink>
        <RouterLink :to="{ name: 'unit-new' }">
          <NButton type="primary" data-new-unit>{{ t('edit.newUnit') }}</NButton>
        </RouterLink>
      </template>
    </PageHead>

    <div class="filters" :class="{ phone: narrow }">
      <template v-if="!narrow">
        <NSelect
          v-model:value="sync"
          :options="syncOptions"
          clearable
          :placeholder="t('units.filterSync')"
          class="f-sync"
          data-sync-filter
        />
        <NSelect
          v-model:value="provider"
          :options="providerOptions"
          clearable
          :placeholder="t('units.filterProvider')"
          class="f-provider"
          data-provider-filter
        />
        <NSelect
          v-model:value="group"
          :options="groupOptions"
          clearable
          :placeholder="t('units.filterGroup')"
          class="f-group"
        />
      </template>
      <NInput v-model:value="q" clearable :placeholder="t('units.searchPlaceholder')" class="f-search" />
      <button
        v-if="narrow"
        type="button"
        class="filter-btn"
        aria-haspopup="dialog"
        data-filter-button
        @click="showFilters = true"
      >
        {{ t('units.filters')
        }}<span v-if="activeFilters" class="badge" data-filter-count>{{ activeFilters }}</span>
      </button>
    </div>
    <NDrawer v-if="narrow" v-model:show="showFilters" placement="bottom" height="auto" :auto-focus="false">
      <div class="sheet" role="dialog" :aria-label="t('units.filters')" data-filter-sheet>
        <span class="grab" aria-hidden="true" />
        <label class="field"
          ><span>{{ t('units.status') }}</span>
          <NSelect
            v-model:value="sync"
            :options="syncOptions"
            clearable
            size="large"
            :placeholder="t('units.filterSync')"
            data-sync-filter
        /></label>
        <label class="field"
          ><span>{{ t('units.provider') }}</span>
          <NSelect
            v-model:value="provider"
            :options="providerOptions"
            clearable
            size="large"
            :placeholder="t('units.filterProvider')"
            data-provider-filter
        /></label>
        <label class="field"
          ><span>{{ t('units.group') }}</span>
          <NSelect
            v-model:value="group"
            :options="groupOptions"
            clearable
            size="large"
            :placeholder="t('units.filterGroup')"
        /></label>
        <NButton type="primary" size="large" block @click="showFilters = false">{{
          t('units.showResults', { count: rows.length })
        }}</NButton>
      </div>
    </NDrawer>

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
      <Card v-if="narrow" class="lines" :class="{ stale: store.stale }" data-unit-lines>
        <UnitLine
          v-for="u in pageRows"
          :key="u.id"
          :unit="u"
          :spark="sparklines.byUnit[u.id] ?? null"
          :now="now"
          class="in-list"
        />
      </Card>
      <Card v-else class="table" :class="{ stale: store.stale }" data-unit-table>
        <NDataTable
          :columns="columns"
          :data="pageRows"
          :row-key="(u: UnitView) => u.id"
          size="small"
          :scroll-x="remPx(61.25)"
          :bordered="false"
          :checked-row-keys="checked"
          @update:checked-row-keys="(keys: Array<string | number>) => (checked = keys.map(String))"
        />
      </Card>
      <Pager :total="rows.length" :page="page" :size="size" @go="go" @size="setSize" />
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
.list {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.filters {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
}
.f-sync {
  width: 9.375rem;
}
.f-provider {
  width: 8.125rem;
}
.f-group {
  width: 9.375rem;
}
.f-search {
  width: 15rem;
}
.stale {
  opacity: 0.6;
}
.batchbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.5rem 0.875rem;
  border: 1px solid var(--accent-line);
  border-radius: var(--r-md);
  background: var(--accent-soft);
  font-size: var(--fs-sm);
}
.table :deep(.n-data-table-th) {
  height: 2.5rem;
  padding: 0 0.75rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.table :deep(.n-data-table-td) {
  height: 3.5rem;
  padding: 0.5rem 0.75rem;
}
:deep(.cell-tags) {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.5rem;
}
:deep(.cell-name) {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
:deep(.cell-name .link) {
  color: var(--text);
  font-weight: 500;
  text-decoration: none;
}
:deep(.cell-name .link:hover) {
  text-decoration: underline;
}
:deep(.cell-name .sub) {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
:deep(.code) {
  font-size: var(--fs-xs);
  letter-spacing: 0.12em;
  color: var(--accent);
}
.lines :deep(.in-list:first-of-type) {
  border-top: 0;
}
.filters.phone {
  flex-wrap: nowrap;
}
.filters.phone .f-search {
  flex: 1 1 auto;
  width: auto;
  min-width: 0;
}
.filter-btn {
  position: relative;
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 0.5rem;
  height: var(--control-h);
  padding: 0 1rem;
  border: 1px solid var(--line-strong);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text);
  font: inherit;
  font-weight: 500;
  cursor: pointer;
}
.badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 1.125rem;
  height: 1.125rem;
  padding: 0 0.3125rem;
  border-radius: var(--r-pill);
  background: var(--accent);
  color: var(--bg);
  font-size: var(--fs-xs);
  font-weight: 600;
  line-height: 1;
}
.sheet {
  display: flex;
  flex-direction: column;
  gap: 0.875rem;
  padding: 0.625rem 1rem calc(1.25rem + env(safe-area-inset-bottom, 0px));
  border-top: 1px solid var(--line-2);
  border-radius: var(--r-lg) var(--r-lg) 0 0;
  background: var(--pop);
  color: var(--text);
}
.grab {
  align-self: center;
  width: 2.25rem;
  height: 0.25rem;
  border-radius: var(--r-pill);
  background: var(--line-strong);
}
.field {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
</style>
