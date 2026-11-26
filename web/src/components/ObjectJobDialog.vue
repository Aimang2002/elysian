<script setup lang="ts">
// Batch adopt / ignore of discovered objects: one job with a step per
// object. The dialog lists what will happen, then follows the job's steps
// live and ends with the summary; a failed object says why (step
// error_code), the others are not affected.
import { NAlert, NButton, NModal, NTag } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { Discovered, Job, JobStep } from '@/api/types'
import { useJobsStore } from '@/stores/jobs'
import { errorMessage } from '@/utils/errors'
import { stepErrorText } from '@/utils/messages'

const props = defineProps<{ show: boolean; action: 'adopt' | 'ignore'; items: Discovered[] }>()
const emit = defineEmits<{ 'update:show': [v: boolean]; done: [] }>()
const { t, te } = useI18n()
const jobs = useJobsStore()

const jobId = ref<string | null>(null)
const busy = ref(false)
const error = ref('')
const live = computed<Job | null>(() => (jobId.value ? (jobs.byId[jobId.value] ?? null) : null))
const finished = computed(() => {
  const s = live.value?.state
  return s === 'succeeded' || s === 'failed' || s === 'rejected' || s === 'canceled'
})
const stepType: Record<JobStep['state'], 'default' | 'info' | 'success' | 'error' | 'warning'> = {
  pending: 'default',
  running: 'info',
  succeeded: 'success',
  failed: 'error',
  skipped: 'warning',
}

function stepOf(d: Discovered): JobStep | undefined {
  return live.value?.steps?.find((s) => s.object?.provider === d.provider && s.object?.name === d.name)
}

watch(
  () => props.show,
  (open) => {
    if (open) {
      jobId.value = null
      error.value = ''
    }
  },
)

watch(finished, (f) => {
  if (f) emit('done')
})

async function run(): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    const objects = props.items.map((d) => ({ provider: d.provider, name: d.name }))
    const j =
      props.action === 'adopt'
        ? await api.adoptBatch(objects.map((object) => ({ object })))
        : await api.ignoreBatch(objects)
    jobs.byId = { ...jobs.byId, [j.id]: j }
    jobId.value = j.id
    await jobs.fetchJob(j.id).catch(() => {})
  } catch (e) {
    error.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="t(action === 'adopt' ? 'inbox.batch.adoptTitle' : 'inbox.batch.ignoreTitle')"
    class="object-job-dialog"
    :mask-closable="!busy"
    :data-object-job="action"
    @update:show="(v: boolean) => emit('update:show', v)"
  >
    <p class="tone-muted">
      {{
        t(action === 'adopt' ? 'inbox.batch.adoptIntro' : 'inbox.batch.ignoreIntro', { count: items.length })
      }}
    </p>
    <ul class="objects">
      <li v-for="d in items" :key="d.provider + '/' + d.name" :data-object-step="d.name">
        <span class="mono">{{ d.name }}</span>
        <span v-if="action === 'adopt'" class="tone-muted">{{
          t('inbox.batch.as', { name: d.suggested_name })
        }}</span>
        <NTag
          v-if="stepOf(d)"
          size="small"
          :type="stepType[stepOf(d)!.state]"
          :bordered="false"
          class="state"
          >{{ t(`jobs.stepStates.${stepOf(d)!.state}`) }}</NTag
        >
        <div v-if="stepOf(d)?.state === 'failed'" class="tone-danger err" data-object-step-error>
          {{ stepErrorText(stepOf(d)!, t, te) }}
        </div>
      </li>
    </ul>
    <div v-if="live && finished && live.summary" class="summary" data-object-job-summary>
      <strong>{{ t('batch.summary', live.summary) }}</strong>
      <RouterLink :to="{ name: 'job', params: { id: live.id } }">{{ t('batch.openJob') }}</RouterLink>
    </div>
    <NAlert v-if="error" type="error" :show-icon="true">{{ error }}</NAlert>
    <template #footer>
      <div class="footer">
        <NButton @click="emit('update:show', false)">{{
          t(live ? 'common.close' : 'common.cancel')
        }}</NButton>
        <NButton v-if="!live" type="primary" :loading="busy" data-object-job-run @click="run">{{
          t('inbox.batch.run')
        }}</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.object-job-dialog {
  width: min(92vw, 560px);
}
.objects {
  list-style: none;
  padding: 0;
  margin: 8px 0;
}
.objects li {
  padding: 4px 0;
  border-bottom: 1px solid var(--ops-border, rgba(127, 127, 127, 0.2));
}
.state {
  margin-left: 8px;
}
.err {
  font-size: 13px;
  margin-top: 2px;
}
.summary {
  display: flex;
  gap: 12px;
  align-items: center;
  flex-wrap: wrap;
  margin: 8px 0;
}
.footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
