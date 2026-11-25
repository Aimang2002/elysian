<script setup lang="ts">
import { NAlert, NButton, NDataTable, NInput, NSelect, NSpace, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import type { Sync, UnitView } from '@/api/types'
import StateView from '@/components/StateView.vue'
import StatusLine from '@/components/StatusLine.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import BootToggle from '@/components/BootToggle.vue'
import UnitActions from '@/components/UnitActions.vue'
import UnitRow from '@/components/UnitRow.vue'
import { useNarrow } from '@/composables/useNarrow'
import { unitRoute } from '@/router'
import { useUnitsStore } from '@/stores/units'

const store = useUnitsStore()
const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const narrow = useNarrow()

const syncs: Sync[] = ['drifted', 'converging', 'held', 'ok']
const sync = ref<Sync | null>(syncs.includes(route.query.sync as Sync) ? (route.query.sync as Sync) : null)
const group = ref<string | null>(typeof route.query.group === 'string' ? route.query.group : null)
const q = ref(typeof route.query.q === 'string' ? route.query.q : '')

watch([sync, group, q], () => {
  void router.replace({
    query: { sync: sync.value ?? undefined, group: group.value ?? undefined, q: q.value || undefined },
  })
})

const syncOptions = computed(() => syncs.map((s) => ({ label: t(`sync.${s}`), value: s })))
const groupOptions = computed(() =>
  store.groups.map((g) => ({ label: g.name || t('common.ungrouped'), value: g.name })),
)

const rows = computed(() => {
  const text = q.value.trim().toLowerCase()
  return store.list.filter(
    (u) =>
      (!sync.value || u.status.sync === sync.value) &&
      (group.value === null || (u.unit.metadata.group ?? '') === group.value) &&
      (!text || `${u.unit.metadata.name} ${u.unit.metadata.title ?? ''}`.toLowerCase().includes(text)),
  )
})

const columns = computed<DataTableColumns<UnitView>>(() => [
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
        h(SyncBadge, { sync: u.status.sync }),
        u.status.restart_required
          ? h(NTag, { size: 'tiny', type: 'warning', bordered: false, style: 'margin-left:4px' }, () =>
              t('restart.badge'),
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
    title: t('units.group'),
    key: 'group',
    width: 110,
    ellipsis: { tooltip: true },
    render: (u) => u.unit.metadata.group || '',
  },
  { title: t('units.pid'), key: 'pid', width: 80, render: (u) => (u.status.pid ? String(u.status.pid) : '') },
  { title: t('units.restarts'), key: 'restarts', width: 80, render: (u) => String(u.status.restarts) },
  { title: '', key: 'actions', width: 200, render: (u) => h(UnitActions, { unit: u }) },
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
        :scroll-x="980"
      />
    </StateView>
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
