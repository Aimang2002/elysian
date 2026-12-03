<script setup lang="ts">
// Batch start/stop/restart: the preview is the server's dry-run plan
// (order, skips, protected units to confirm), never recomputed here;
// after confirming, the job's steps update live and end in a summary.
import { NButton, NCheckbox, NInput, NModal, NSpace, NSpin, NTag } from 'naive-ui'
import Notice from '@/ui/Notice.vue'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { BatchAction, BatchTargets, Job, JobStep } from '@/api/types'
import { unitRoute } from '@/router'
import PlanNotes from '@/components/PlanNotes.vue'
import { useJobsStore } from '@/stores/jobs'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { skipText } from '@/utils/messages'

const props = defineProps<{ show: boolean; action: BatchAction; targets: BatchTargets; title?: string }>()
const emit = defineEmits<{ 'update:show': [v: boolean] }>()
const { t, te } = useI18n()
const units = useUnitsStore()
const jobs = useJobsStore()

const plan = ref<Job | null>(null)
const loading = ref(false)
const error = ref('')
const confirms = ref<Record<string, string>>({})
const jobId = ref<string | null>(null)
const submitting = ref(false)
// Across the selection (SPEC-0005 3.2): starting brings along dependencies
// that are not running unless unticked; stopping only warns about running
// dependents unless ticked.
const withDependencies = ref(true)
const withDependents = ref(false)
const depOptions = computed(() => ({
  withDependencies: props.action === 'start' && withDependencies.value,
  withDependents: props.action === 'stop' && withDependents.value,
}))
// Why a step that was not selected is in the plan, by unit id.
const addedBy = computed(() => {
  const out: Record<string, string> = {}
  for (const layer of plan.value?.plan?.layers ?? [])
    for (const s of layer) if (s.unit && s.added) out[s.unit] = s.added
  return out
})

const live = computed<Job | null>(() => (jobId.value ? (jobs.byId[jobId.value] ?? null) : null))
const shown = computed(() => live.value ?? plan.value)
const layers = computed(() => {
  const out: JobStep[][] = []
  for (const s of shown.value?.steps ?? []) (out[s.layer] ??= []).push(s)
  return out.filter(Boolean)
})
const required = computed(() => plan.value?.plan?.confirm_required ?? [])
const runnable = computed(() => (plan.value?.steps ?? []).filter((s) => s.state !== 'skipped').length)
const confirmed = computed(() => required.value.every((n) => confirms.value[n]?.trim() === n))
const finished = computed(() => {
  const s = live.value?.state
  return s === 'succeeded' || s === 'failed' || s === 'rejected' || s === 'canceled'
})
const failedSteps = computed(() => (live.value?.steps ?? []).filter((s) => s.state === 'failed'))

function unitName(id: string): string {
  const u = units.units[id]
  return u?.unit.metadata.title || id.split('/').pop() || id
}
function stepState(s: JobStep): string {
  if (!live.value && s.state === 'pending') return t('batch.willRun')
  return t(`jobs.stepStates.${s.state}`)
}
const stepType: Record<JobStep['state'], 'default' | 'info' | 'success' | 'error' | 'warning'> = {
  pending: 'default',
  running: 'info',
  succeeded: 'success',
  failed: 'error',
  skipped: 'warning',
}

async function preview(): Promise<void> {
  plan.value = null
  jobId.value = null
  error.value = ''
  confirms.value = {}
  loading.value = true
  try {
    plan.value = await api.batch(props.action, props.targets, { dryRun: true, ...depOptions.value })
  } catch (e) {
    error.value = errorMessage(e, t, te)
  } finally {
    loading.value = false
  }
}

async function run(): Promise<void> {
  submitting.value = true
  error.value = ''
  try {
    const j = await api.batch(props.action, props.targets, { confirm: required.value, ...depOptions.value })
    jobId.value = j.id
    jobs.byId = { ...jobs.byId, [j.id]: j }
    await jobs.fetchJob(j.id).catch(() => {})
  } catch (e) {
    if (!(e instanceof ApiError && e.code === 'confirmation_cancelled')) error.value = errorMessage(e, t, te)
  } finally {
    submitting.value = false
  }
}

watch(
  () => props.show,
  (open) => {
    if (open) {
      withDependencies.value = true
      withDependents.value = false
      void preview()
    }
  },
  { immediate: true },
)
watch([withDependencies, withDependents], () => {
  if (props.show && !live.value) void preview()
})
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title ?? t(`batch.title.${action}`)"
    style="max-width: 37.5rem"
    :mask-closable="!submitting"
    @update:show="(v: boolean) => emit('update:show', v)"
  >
    <div data-batch-dialog :data-batch-phase="live ? (finished ? 'done' : 'running') : 'preview'">
      <div v-if="loading" class="center"><NSpin size="small" /></div>
      <Notice v-if="error" class="block" data-batch-error>{{ error }}</Notice>
      <template v-if="shown">
        <div v-if="!live && (action === 'start' || action === 'stop')" class="dep-option">
          <NCheckbox v-if="action === 'start'" v-model:checked="withDependencies" data-with-dependencies>{{
            t('plan.withDependencies')
          }}</NCheckbox>
          <NCheckbox v-else v-model:checked="withDependents" data-with-dependents>{{
            t('plan.withDependents')
          }}</NCheckbox>
        </div>
        <p v-if="!live" class="tone-muted intro">
          {{ t('batch.previewIntro', { count: runnable, total: shown.steps?.length ?? 0 }) }}
        </p>
        <div v-for="(layer, i) in layers" :key="i" class="layer" :data-layer="i">
          <div class="layer-head tone-muted">
            {{ layers.length > 1 ? t('batch.layer', { n: i + 1 }) : t('batch.oneLayer') }}
          </div>
          <div v-for="s in layer" :key="s.unit" class="step" :data-batch-step="s.unit" :data-state="s.state">
            <NTag size="small" :type="stepType[s.state]" :bordered="false">{{ stepState(s) }}</NTag>
            <RouterLink :to="unitRoute(s.unit!)" class="unit">{{ unitName(s.unit!) }}</RouterLink>
            <NTag
              v-if="addedBy[s.unit!]"
              size="small"
              :bordered="false"
              type="info"
              :data-added="addedBy[s.unit!]"
              >{{ t(`plan.addedTag.${addedBy[s.unit!]}`) }}</NTag
            >
            <span v-if="s.state === 'skipped' && s.skip_code" class="tone-muted reason">{{
              skipText(s, t, te, unitName)
            }}</span>
            <div v-if="s.error" class="tone-danger err">{{ s.error }}</div>
          </div>
        </div>

        <PlanNotes v-if="!live" :job="plan" :show-added="false" />

        <div v-if="!live && required.length" class="protected" data-batch-protected>
          <p>{{ t('batch.protectedIntro') }}</p>
          <div v-for="n in required" :key="n" class="confirm-row">
            <span class="mono">{{ n }}</span>
            <NInput
              v-model:value="confirms[n]"
              size="small"
              :placeholder="t('batch.typeName', { name: n })"
              :data-confirm-input="n"
            />
          </div>
        </div>

        <div v-if="live && finished && live.summary" class="summary" data-batch-summary>
          <strong>{{ t('batch.summary', live.summary) }}</strong>
          <ul v-if="failedSteps.length" class="failed">
            <li v-for="s in failedSteps" :key="s.unit">
              <RouterLink :to="unitRoute(s.unit!)">{{ unitName(s.unit!) }}</RouterLink>
            </li>
          </ul>
          <RouterLink :to="{ name: 'job', params: { id: live.id } }" data-batch-job-link>{{
            t('batch.openJob')
          }}</RouterLink>
        </div>
      </template>
    </div>
    <template #footer>
      <NSpace justify="end">
        <NButton @click="emit('update:show', false)">{{
          live ? t('common.close') : t('common.cancel')
        }}</NButton>
        <NButton
          v-if="!live"
          type="primary"
          :loading="submitting"
          :disabled="!plan || runnable === 0 || !confirmed"
          data-batch-run
          @click="run"
          >{{ t(`batch.run.${action}`, { count: runnable }) }}</NButton
        >
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.center {
  display: flex;
  justify-content: center;
  padding: 1rem;
}
.block {
  margin-bottom: 0.75rem;
}
.intro {
  margin: 0 0 0.625rem;
}
.dep-option {
  margin-bottom: 0.625rem;
}
.layer {
  margin-bottom: 0.625rem;
}
.layer-head {
  font-size: var(--fs-xs);
  margin-bottom: 0.25rem;
}
.step {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
  padding: 0.1875rem 0;
}
.reason {
  font-size: 0.78125rem;
}
.err {
  flex-basis: 100%;
  font-size: var(--fs-xs);
  padding-left: 0.25rem;
}
.protected {
  margin-top: 0.75rem;
  padding: 0.625rem;
  border-radius: 0.5rem;
  background: var(--warn-soft);
}
.protected p {
  margin: 0 0 0.5rem;
}
.confirm-row {
  display: grid;
  grid-template-columns: minmax(5rem, auto) 1fr;
  align-items: center;
  gap: 0.5rem;
  margin-bottom: 0.375rem;
}
.summary {
  margin-top: 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}
.failed {
  margin: 0;
  padding-left: 1.125rem;
}
</style>
