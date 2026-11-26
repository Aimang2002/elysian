<script setup lang="ts">
// One job with its steps, kept current through job.updated events.
import { NAlert, NButton, NCard, NDescriptions, NDescriptionsItem, NTag } from 'naive-ui'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { jobErrorText, jobReason, skipText, stepErrorText } from '@/utils/messages'

import type { Job, JobState, JobStep } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { unitRoute } from '@/router'
import { useJobsStore } from '@/stores/jobs'
import { formatTime } from '@/utils/format'

const props = defineProps<{ id: string }>()
const store = useJobsStore()
const { t, te } = useI18n()
const loading = ref(true)
const error = ref<unknown>(null)
const job = computed(() => store.byId[props.id])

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
const stepType: Record<JobStep['state'], 'default' | 'info' | 'success' | 'error'> = {
  pending: 'default',
  running: 'info',
  succeeded: 'success',
  failed: 'error',
  skipped: 'default',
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
function effectText(code: string): string {
  return te(`preflight.effect.${code}`) ? t(`preflight.effect.${code}`) : code
}

async function load(): Promise<void> {
  loading.value = true
  try {
    await store.fetchJob(props.id)
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
onMounted(load)
watch(() => props.id, load)
</script>

<template>
  <div class="page">
    <RouterLink :to="{ name: 'jobs' }">
      <NButton size="small" quaternary>{{ t('jobs.back') }}</NButton>
    </RouterLink>
    <StateView
      :loading="loading && !job"
      :error="!job ? error : null"
      :empty="!loading && !job"
      :empty-text="t('jobs.notFound')"
      @retry="load"
    >
      <template v-if="job">
        <h1 class="title mono">{{ t('jobs.detailTitle', { id: job.id }) }}</h1>
        <NCard size="small" class="block">
          <NDescriptions :column="1" label-placement="left" size="small">
            <NDescriptionsItem :label="t('jobs.action')">{{ jobLabel(job) }}</NDescriptionsItem>
            <NDescriptionsItem :label="t('jobs.state')">
              <NTag size="small" :type="stateType[job.state]" :bordered="false" data-job-state>{{
                t(`jobs.states.${job.state}`)
              }}</NTag>
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('jobs.principal')"
              >{{ job.principal.kind }}:{{ job.principal.name ?? job.principal.id }}</NDescriptionsItem
            >
            <NDescriptionsItem v-if="job.reason || job.reason_code" :label="t('jobs.reason')">
              <span data-job-reason>{{ jobReason(job, t, te) }}</span>
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('jobs.created')">{{ formatTime(job.created_at) }}</NDescriptionsItem>
            <NDescriptionsItem v-if="job.summary" :label="t('jobs.result')">
              <span data-job-summary>{{ t('jobs.summary', job.summary) }}</span>
            </NDescriptionsItem>
            <NDescriptionsItem v-if="job.finished_at" :label="t('jobs.finished')">{{
              formatTime(job.finished_at)
            }}</NDescriptionsItem>
          </NDescriptions>
        </NCard>
        <NAlert v-if="job.error" type="error" class="block" :show-icon="true">{{
          jobErrorText(job, t, te)
        }}</NAlert>
        <NCard v-if="job.preflight?.effects?.length" size="small" :title="t('jobs.effects')" class="block">
          <ul class="list">
            <li v-for="e in job.preflight.effects" :key="e.code">{{ effectText(e.code) }}</li>
          </ul>
        </NCard>
        <NCard size="small" :title="t('jobs.steps')" class="block">
          <div v-for="(s, i) in job.steps ?? []" :key="i" class="step" data-step>
            <span class="mono tone-muted layer">{{ s.layer + 1 }}</span>
            <NTag size="small" :type="stepType[s.state]" :bordered="false">{{
              t(`jobs.stepStates.${s.state}`)
            }}</NTag>
            <span>{{ actionLabel(s.action) }}</span>
            <RouterLink v-if="s.unit" :to="unitRoute(s.unit)" class="mono">{{ s.unit }}</RouterLink>
            <span v-else-if="s.object" class="mono" data-step-object
              >{{ s.object.provider }}/{{ s.object.name }}</span
            >
            <span v-if="s.started_at" class="tone-muted time">{{ formatTime(s.started_at) }}</span>
            <span v-if="s.state === 'skipped' && s.skip_code" class="tone-muted" data-skip-reason>{{
              skipText(s, t, te)
            }}</span>
            <div v-if="s.error" class="tone-danger err" data-step-error>{{ stepErrorText(s, t, te) }}</div>
          </div>
        </NCard>
      </template>
    </StateView>
  </div>
</template>

<style scoped>
.title {
  font-size: 18px;
  margin: 12px 0;
}
.block {
  margin-bottom: 12px;
}
.list {
  margin: 0;
  padding-left: 18px;
}
.step {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 6px 0;
  border-bottom: 1px solid var(--ops-border);
}
.layer {
  width: 18px;
}
.time {
  font-size: 12px;
}
.err {
  width: 100%;
  font-size: 12px;
}
</style>
