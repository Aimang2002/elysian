<script setup lang="ts">
import { NButton, NDataTable, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { jobErrorText, jobReason } from '@/utils/messages'

import type { Job, JobState } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useJobsStore } from '@/stores/jobs'
import { formatTime, unitName } from '@/utils/format'

const store = useJobsStore()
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
function actionLabel(a: string): string {
  return te(`jobs.actions.${a}`) ? t(`jobs.actions.${a}`) : a
}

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
    width: 170,
    render: (j) =>
      h(RouterLink, { to: { name: 'job', params: { id: j.id } }, 'data-job-link': j.id }, () =>
        formatTime(j.created_at),
      ),
  },
  { title: t('jobs.action'), key: 'action', width: 100, render: (j) => jobLabel(j) },
  {
    title: t('jobs.targets'),
    key: 'targets',
    // discovered.* jobs name objects; an adopt job also lists the units it created.
    render: (j) =>
      (j.targets.length ? j.targets.map(unitName) : (j.objects ?? []).map((o) => o.name)).join(', '),
  },
  {
    title: t('jobs.state'),
    key: 'state',
    width: 100,
    render: (j) =>
      h(NTag, { size: 'small', type: stateType[j.state], bordered: false }, () =>
        t(`jobs.states.${j.state}`),
      ),
  },
  {
    title: t('jobs.principal'),
    key: 'principal',
    width: 160,
    render: (j) => `${j.principal.kind}:${j.principal.name ?? j.principal.id}`,
  },
  { title: t('jobs.reason'), key: 'reason', render: (j) => jobReason(j, t, te) },
])

onMounted(() => void store.load())
</script>

<template>
  <div class="page">
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.items.length === 0"
      :empty-text="t('jobs.empty')"
      @retry="store.load()"
    >
      <NDataTable
        :columns="columns"
        :data="store.items"
        :row-key="(j: Job) => j.id"
        size="small"
        :scroll-x="900"
      />
      <NButton v-if="store.nextCursor" class="more" size="small" @click="store.loadMore()">{{
        t('common.loadMore')
      }}</NButton>
    </StateView>
  </div>
</template>

<style scoped>
.more {
  margin-top: 12px;
}
:deep(.step) {
  margin: 4px 0;
}
:deep(.err) {
  font-size: 12px;
  margin-top: 2px;
}
</style>
