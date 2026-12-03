<script setup lang="ts">
// Jobs, newest first, in a card; a row opens the job, and expands to its steps.
import { NDataTable, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Job, JobState } from '@/api/types'
import NewRecords from '@/components/NewRecords.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePhone } from '@/composables/useNarrow'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { useJobsStore } from '@/stores/jobs'
import Card from '@/ui/Card.vue'
import PageHead from '@/ui/PageHead.vue'
import { formatTime, unitName } from '@/utils/format'
import { jobActionLabel, jobErrorText, jobReason } from '@/utils/messages'
import { remPx } from '@/utils/rem'

const store = useJobsStore()
const phone = usePhone()
const { t, te } = useI18n()

const stateType: Record<JobState, 'default' | 'info' | 'success' | 'warning' | 'error'> = {
  planned: 'default',
  queued: 'info',
  pending_approval: 'warning',
  running: 'info',
  succeeded: 'success',
  failed: 'error',
  rejected: 'error',
  canceled: 'default',
}

// Deleting a unit whose provider leaves the object alone is "取消纳管".
function jobLabel(j: Job): string {
  if (j.action === 'unit.delete' && j.preflight?.effects?.some((e) => e.code === 'delete_config_only'))
    return t('edit.unregister')
  return actionLabel(j.action)
}
const actionLabel = (a: string): string => jobActionLabel(a, t, te)

const names = (j: Job): string =>
  (j.targets.length ? j.targets.map(unitName) : (j.objects ?? []).map((o) => o.name)).join(', ')

const columns = computed<DataTableColumns<Job>>(() => [
  {
    type: 'expand',
    renderExpand: (j) =>
      h('div', { class: 'steps' }, [
        ...(j.steps ?? []).map((s) =>
          h('div', { class: 'step' }, [
            h(
              NTag,
              {
                size: 'small',
                type: s.state === 'failed' ? 'error' : s.state === 'succeeded' ? 'success' : 'default',
                bordered: false,
              },
              () => s.state,
            ),
            ' ',
            h('span', { class: 'mono' }, s.unit),
            s.error ? h('div', { class: 'tone-danger err' }, s.error) : null,
          ]),
        ),
        j.error ? h('div', { class: 'tone-danger err' }, jobErrorText(j, t, te)) : null,
      ]),
  },
  {
    title: t('jobs.created'),
    key: 'created_at',
    width: remPx(10.625),
    render: (j) =>
      h(RouterLink, { to: { name: 'job', params: { id: j.id } }, 'data-job-link': j.id }, () =>
        formatTime(j.created_at),
      ),
  },
  {
    title: t('jobs.action'),
    key: 'action',
    width: remPx(8.125),
    // The raw action name is for the tooltip (and the job's own page).
    render: (j) => h('span', { title: j.action }, jobLabel(j)),
  },
  {
    title: t('jobs.targets'),
    key: 'targets',
    // discovered.* jobs name objects; an adopt job also lists the units it created. Who did it and
    // why go on a second line, so the table needs no sideways scrolling at 1024px.
    render: (j) =>
      h('div', { class: 'targets' }, [
        h('div', { class: 'names', title: names(j) }, names(j)),
        h(
          'div',
          { class: 'who' },
          [`${j.principal.kind}:${j.principal.name ?? j.principal.id}`, jobReason(j, t, te)]
            .filter(Boolean)
            .join(' · '),
        ),
      ]),
  },
  {
    title: t('jobs.state'),
    key: 'state',
    width: remPx(6.25),
    render: (j) =>
      h(NTag, { size: 'small', type: stateType[j.state], bordered: false }, () =>
        t(`jobs.states.${j.state}`),
      ),
  },
])

const { page, size, offset, go, setSize, clamp } = usePager('jobs')
watch(
  [offset, size],
  async ([o, s]) => {
    await store.load(o, s)
    clamp(store.total)
  },
  { immediate: true },
)
</script>

<template>
  <div class="jobs">
    <PageHead :crumb="navCrumb(t, 'jobs')" :title="t('jobs.title')" :summary="t('jobs.intro')" />
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.items.length === 0"
      :empty-text="t('jobs.empty')"
      @retry="store.load()"
    >
      <NewRecords :count="store.newCount" @first="go(1)" />
      <Card v-if="phone" class="lines" data-jobs-lines>
        <RouterLink
          v-for="j in store.items"
          :key="j.id"
          :to="{ name: 'job', params: { id: j.id } }"
          class="line"
          :data-job-link="j.id"
        >
          <span class="when">{{ formatTime(j.created_at) }}</span>
          <NTag size="small" :type="stateType[j.state]" :bordered="false">{{
            t(`jobs.states.${j.state}`)
          }}</NTag>
          <span class="what">{{ jobLabel(j) }}</span>
          <span class="who">{{
            (j.targets.length ? j.targets.map(unitName) : (j.objects ?? []).map((o) => o.name)).join(', ')
          }}</span>
        </RouterLink>
      </Card>
      <Card v-else class="table" data-jobs-table>
        <NDataTable
          :columns="columns"
          :data="store.items"
          :row-key="(j: Job) => j.id"
          size="small"
          :bordered="false"
          table-layout="fixed"
        />
      </Card>
      <Pager :total="store.total" :page="page" :size="size" @go="go" @size="setSize" />
    </StateView>
  </div>
</template>

<style scoped>
.jobs {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.line {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 0.25rem 0.625rem;
  align-items: center;
  min-height: 3.5rem;
  padding: 0.625rem 1rem;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
}
.line:first-of-type {
  border-top: 0;
}
.line:hover {
  background: var(--hover);
  text-decoration: none;
}
.when {
  white-space: nowrap;
}
.what {
  grid-column: 1;
  font-size: var(--fs-sm);
}
.who {
  grid-column: 1 / -1;
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
  text-overflow: ellipsis;
}
.table :deep(.n-data-table-th) {
  height: 2.5rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.table :deep(.n-data-table-td) {
  padding: 0.625rem 0.75rem;
}
:deep(.targets .names) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
:deep(.targets .who) {
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  text-overflow: ellipsis;
  white-space: nowrap;
}
:deep(.step) {
  margin: 0.25rem 0;
}
:deep(.err) {
  margin-top: 2px;
  font-size: var(--fs-xs);
}
</style>
