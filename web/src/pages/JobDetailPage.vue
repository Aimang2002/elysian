<script setup lang="ts">
// One job with its steps, kept current through job.updated events.
import { NTag } from 'naive-ui'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Job, JobState, JobStep } from '@/api/types'
import PlanNotes from '@/components/PlanNotes.vue'
import StateView from '@/components/StateView.vue'
import { unitRoute } from '@/router'
import { navCrumb } from '@/shell/nav'
import { useJobsStore } from '@/stores/jobs'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import FactList, { type Fact } from '@/ui/FactList.vue'
import PageHead from '@/ui/PageHead.vue'
import { formatTime } from '@/utils/format'
import { addedNames } from '@/utils/plan'
import { jobActionLabel, jobErrorText, jobReason, skipText, stepErrorText } from '@/utils/messages'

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
const actionLabel = (a: string): string => jobActionLabel(a, t, te)
function effectText(code: string): string {
  return te(`preflight.effect.${code}`) ? t(`preflight.effect.${code}`) : code
}

// Units the plan brought along (dependencies of a start, dependents of a
// stop); the job page says so, so the extra units are never a surprise.
const planAdds = computed(() =>
  addedNames(job.value, 'dependency').concat(addedNames(job.value, 'dependent')),
)

const facts = computed<Fact[]>(() => {
  const j = job.value
  if (!j) return []
  const out: Fact[] = [
    { key: 'action', label: t('jobs.action'), value: jobLabel(j), mono: false },
    { key: 'rawAction', label: t('jobs.rawAction'), value: j.action },
    { key: 'state', label: t('jobs.state'), value: t(`jobs.states.${j.state}`), mono: false },
    {
      key: 'principal',
      label: t('jobs.principal'),
      value: `${j.principal.kind}:${j.principal.name ?? j.principal.id}`,
      mono: false,
    },
  ]
  if (j.reason || j.reason_code)
    out.push({ key: 'reason', label: t('jobs.reason'), value: jobReason(j, t, te), mono: false })
  out.push({ key: 'created', label: t('jobs.created'), value: formatTime(j.created_at), mono: false })
  if (j.summary)
    out.push({ key: 'summary', label: t('jobs.result'), value: t('jobs.summary', j.summary), mono: false })
  if (j.finished_at)
    out.push({ key: 'finished', label: t('jobs.finished'), value: formatTime(j.finished_at), mono: false })
  return out
})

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
  <div class="job">
    <PageHead :crumb="navCrumb(t, 'jobs')" :title="t('jobs.detailTitle', { id: job?.id ?? id })">
      <template #actions>
        <RouterLink :to="{ name: 'jobs' }" class="back">{{ t('jobs.back') }}</RouterLink>
      </template>
    </PageHead>
    <StateView
      :loading="loading && !job"
      :error="!job ? error : null"
      :empty="!loading && !job"
      :empty-text="t('jobs.notFound')"
      @retry="load"
    >
      <template v-if="job">
        <Card :aria-label="t('jobs.detailTitle', { id: job.id })">
          <div class="body">
            <FactList :rows="facts">
              <template #value="{ row }">
                <NTag
                  v-if="row.key === 'state'"
                  size="small"
                  :type="stateType[job.state]"
                  :bordered="false"
                  data-job-state
                  >{{ row.value }}</NTag
                >
                <span v-else-if="row.key === 'reason'" data-job-reason>{{ row.value }}</span>
                <span v-else-if="row.key === 'summary'" data-job-summary>{{ row.value }}</span>
                <template v-else>{{ row.value }}</template>
              </template>
            </FactList>
          </div>
        </Card>
        <Card v-if="planAdds.length" data-job-added>
          <CardHead code="PLAN" :title="t('jobs.plan')" />
          <div class="pad"><PlanNotes :job="job" /></div>
        </Card>
        <Card v-if="job.error" tone="danger" data-job-error>
          <p class="error-text">{{ jobErrorText(job, t, te) }}</p>
        </Card>
        <Card v-if="job.preflight?.effects?.length">
          <CardHead code="EFFECTS" :title="t('jobs.effects')" />
          <ul class="list">
            <li v-for="e in job.preflight.effects" :key="e.code">{{ effectText(e.code) }}</li>
          </ul>
        </Card>
        <Card>
          <CardHead code="STEPS" :title="t('jobs.steps')" />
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
        </Card>
      </template>
    </StateView>
  </div>
</template>

<style scoped>
.job {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.back {
  font-size: var(--fs-sm);
}
.body {
  padding: 0.25rem 1.25rem 0.5rem;
}
.pad {
  padding: 0.25rem 1.25rem 0.875rem;
}
.error-text {
  margin: 0;
  padding: 0.875rem 1.25rem;
  color: var(--danger);
}
.list {
  margin: 0;
  padding: 0.75rem 1.25rem 0.875rem 2.375rem;
  font-size: var(--fs-sm);
}
.step {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.625rem 1.25rem;
  border-bottom: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.step:last-child {
  border-bottom: 0;
}
.layer {
  width: 1.125rem;
}
.time {
  font-size: var(--fs-xs);
}
.err {
  width: 100%;
  font-size: var(--fs-xs);
}
</style>
