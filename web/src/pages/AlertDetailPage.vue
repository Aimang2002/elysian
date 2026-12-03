<script setup lang="ts">
// One alert (SPEC-0006 3.7): the facts, acknowledge and silence, the
// suggested action and the timeline. The suggested action is the unit's
// primary action from status/primary-action.ts, shown with the same row as
// the overview's attention card: a person clicks it, and it goes through
// the usual confirmation and policy checks. Nothing runs by itself.
import { NButton, NDropdown, NForm, NFormItem, NInput, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { Alert, AlertTimelineEntry, SilenceMatch } from '@/api/types'
import NewRecords from '@/components/NewRecords.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePager } from '@/composables/usePager'
import { unitRoute } from '@/router'
import { navCrumb } from '@/shell/nav'
import { useAlertsStore } from '@/stores/alerts'
import { useUnitsStore } from '@/stores/units'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import FactList, { type Fact } from '@/ui/FactList.vue'
import Notice from '@/ui/Notice.vue'
import PageHead from '@/ui/PageHead.vue'
import StatusDot from '@/ui/StatusDot.vue'
import { alertSeconds, alertTarget, ruleLabel, severityTone } from '@/utils/alerts'
import { errorMessage } from '@/utils/errors'
import { formatPoint, formatSpan } from '@/utils/format'

import AttentionRow from './overview/AttentionRow.vue'

const props = defineProps<{ id: string }>()
const { t, te } = useI18n()
const message = useMessage()
const units = useUnitsStore()
const alerts = useAlertsStore()

const alert = ref<Alert | null>(null)
const timeline = ref<AlertTimelineEntry[]>([])
const timelineTotal = ref(0)
const timelineNew = ref(0)
const { page, size, offset, go, setSize, clamp } = usePager('alert-timeline')
const loading = ref(false)
const error = ref<unknown>(null)
const busy = ref(false)
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

async function load(): Promise<void> {
  loading.value = true
  try {
    const r = await api.getAlert(props.id, { offset: offset.value, limit: size.value })
    alert.value = r.alert
    timeline.value = r.timeline
    timelineTotal.value = r.total
    timelineNew.value = 0
    clamp(r.total)
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
onMounted(load)
watch(() => props.id, load)
watch([offset, size], load)
// Live: page 1 reloads; a later page only counts the new entries.
watch(
  () => alerts.version,
  async () => {
    if (page.value === 1) return load()
    try {
      const r = await api.getAlert(props.id, { offset: 0, limit: 1 })
      alert.value = r.alert
      timelineNew.value = Math.max(0, r.total - timelineTotal.value)
    } catch {
      // The next event tries again.
    }
  },
)

const target = computed(() => (alert.value ? alertTarget(alert.value, units.units, t) : ''))
const title = computed(() =>
  alert.value ? `${target.value} · ${ruleLabel(alert.value.rule, t, te)}` : props.id,
)
const unitView = computed(() => (alert.value?.unit ? units.units[alert.value.unit] : undefined))
const active = computed(() => alert.value !== null && alert.value.state !== 'resolved')

const facts = computed<Fact[]>(() => {
  const a = alert.value
  if (!a) return []
  const p = (iso?: string) => formatPoint(iso, t, now.value)
  const rows: Fact[] = [
    {
      key: 'severity',
      label: t('alerts.detail.severity'),
      value: t(`alerts.severity.${a.severity}`),
      mono: false,
    },
    { key: 'state', label: t('alerts.detail.state'), value: t(`alerts.state.${a.state}`), mono: false },
    { key: 'target', label: t('alerts.detail.target'), value: a.target },
    {
      key: 'rule',
      label: t('alerts.detail.rule'),
      value: `${ruleLabel(a.rule, t, te)} (${a.rule})`,
      mono: false,
    },
    { key: 'startsAt', label: t('alerts.detail.startsAt'), value: p(a.starts_at), mono: false },
  ]
  if (a.fired_at)
    rows.push({ key: 'firedAt', label: t('alerts.detail.firedAt'), value: p(a.fired_at), mono: false })
  if (a.acknowledged_at)
    rows.push({
      key: 'acknowledgedAt',
      label: t('alerts.detail.acknowledgedAt'),
      value: `${p(a.acknowledged_at)} · ${a.acknowledged_by ?? ''}`,
      mono: false,
    })
  if (a.resolved_at)
    rows.push({
      key: 'resolvedAt',
      label: t('alerts.detail.resolvedAt'),
      value: p(a.resolved_at),
      mono: false,
    })
  rows.push({
    key: 'duration',
    label: t('alerts.detail.duration'),
    value: formatSpan(alertSeconds(a, now.value), t),
    mono: false,
  })
  rows.push({ key: 'notifications', label: t('alerts.detail.notifications'), value: String(a.notifications) })
  return rows
})
const note = computed(() => {
  const a = alert.value
  if (!a) return ''
  if (a.suppressed) return t(`alerts.suppressed.${a.suppressed.code}`, { unit: a.suppressed.unit ?? '' })
  if (a.silenced_by && a.state !== 'resolved') return t('alerts.silenced')
  return ''
})

// --- acknowledge and silence ---------------------------------------------------
async function ack(): Promise<void> {
  if (!alert.value) return
  busy.value = true
  try {
    alert.value = await api.ackAlert(alert.value.id)
    message.success(t('alerts.ops.acked'))
    void alerts.load()
    await load()
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}

function defaultMatch(a: Alert): SilenceMatch {
  if (a.unit) return { units: [a.unit], rules: [a.rule] }
  if (a.rule === 'provider_unavailable') return { providers: [a.target], rules: [a.rule] }
  return { rules: [a.rule] }
}

const silenceOptions = computed(() => [
  { key: '1h', label: t('alerts.ops.for1h') },
  { key: '4h', label: t('alerts.ops.for4h') },
  { key: '24h', label: t('alerts.ops.for1d') },
  { key: 'custom', label: t('alerts.ops.custom') },
])
const showCustom = ref(false)
const custom = ref({ duration: '2h', comment: '' })

async function silence(duration: string, comment = ''): Promise<void> {
  if (!alert.value) return
  busy.value = true
  try {
    const s = await api.createSilence({
      match: defaultMatch(alert.value),
      duration,
      comment: comment || undefined,
    })
    message.success(t('alerts.ops.silenced', { time: formatPoint(s.ends_at, t, Date.now()) }))
    showCustom.value = false
    void alerts.load()
    await load()
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}

/** "3d" is not a Go duration: days become hours. */
function normalizeDuration(v: string): string {
  const m = /^\s*(\d+)\s*d\s*$/.exec(v)
  return m ? `${Number(m[1]) * 24}h` : v.trim()
}

function onSilence(key: string): void {
  if (key === 'custom') {
    showCustom.value = true
    return
  }
  void silence(key)
}

// --- timeline ------------------------------------------------------------------------
function entryText(e: AlertTimelineEntry): string {
  const key = `alerts.timeline.${e.kind}`
  if (e.kind.startsWith('remediation') && e.detail && te(key)) {
    // "action|attempt|attempts|job id or reason code" (SPEC-0007 3.6).
    const [action = '', attempt = '', attempts = '', extra = ''] = e.detail.split('|')
    const why = te(`policyReason.${extra}`) ? t(`policyReason.${extra}`) : extra
    return t(key, {
      action: te(`runbooks.actionNames.${action}`) ? t(`runbooks.actionNames.${action}`) : action,
      attempt,
      attempts,
      why,
    })
  }
  let s = te(key) ? t(key, { channel: e.channel ?? '' }) : e.kind
  if (e.reminder) s += ` · ${t('alerts.timeline.reminder')}`
  if (e.recovery) s += ` · ${t('alerts.timeline.recovery')}`
  return s
}
function entryDetail(e: AlertTimelineEntry): string {
  if (e.kind === 'channel_skipped' && e.detail && te(`notify.reasons.${e.detail}`))
    return t(`notify.reasons.${e.detail}`)
  if (e.actor) return t('alerts.timeline.by', { who: e.actor })
  if (e.kind === 'fired' || e.kind === 'escalated') return e.detail ? t(`alerts.severity.${e.detail}`) : ''
  return e.detail ?? ''
}
function entryTone(e: AlertTimelineEntry) {
  if (e.kind === 'notify_failed' || e.kind === 'remediation_failed' || e.kind === 'remediation_exhausted')
    return 'danger' as const
  if (e.kind === 'remediation') return 'busy' as const
  if (e.kind === 'remediation_refused') return 'warn' as const
  if (e.kind === 'fired' || e.kind === 'escalated') return severityTone(alert.value?.severity ?? 'warning')
  if (e.kind === 'resolved' || e.kind === 'notified') return 'ok' as const
  return 'muted' as const
}
</script>

<template>
  <div class="detail" data-alert-detail>
    <PageHead :crumb="navCrumb(t, 'alerts')" :title="title" :summary="alert?.summary.split('\n')[0]">
      <template v-if="active" #actions>
        <NButton v-if="alert?.state === 'firing'" type="primary" :loading="busy" data-ack @click="ack">{{
          t('alerts.ops.ack')
        }}</NButton>
        <NDropdown trigger="click" :options="silenceOptions" @select="onSilence">
          <NButton :disabled="busy" data-silence>{{ t('alerts.ops.silence') }}</NButton>
        </NDropdown>
      </template>
    </PageHead>

    <StateView :loading="loading && !alert" :error="alert ? null : error" @retry="load">
      <template v-if="alert">
        <Notice v-if="note" tone="info" data-alert-note>{{ note }}</Notice>

        <Card data-alert-facts>
          <CardHead code="ALERT" :title="t('alerts.detail.overview')" compact>
            <RouterLink v-if="alert.unit && unitView" :to="unitRoute(alert.unit)">{{
              t('alerts.detail.openUnit')
            }}</RouterLink>
          </CardHead>
          <div class="pad">
            <FactList :rows="facts" />
            <pre v-if="alert.summary.includes('\n')" class="reason" data-alert-reason>{{
              alert.summary
            }}</pre>
          </div>
        </Card>

        <Card v-if="active" data-alert-suggest>
          <CardHead code="SUGGEST" :title="t('alerts.suggest.title')" compact />
          <p class="pad hint">{{ t('alerts.suggest.hint') }}</p>
          <AttentionRow v-if="unitView" :unit="unitView" />
          <p v-else-if="alert.unit" class="pad tone-muted">
            {{ t('alerts.suggest.unitGone', { id: alert.unit }) }}
          </p>
          <p v-else class="pad tone-muted">{{ t('alerts.suggest.noUnit') }}</p>
        </Card>

        <Card data-alert-timeline>
          <CardHead code="TIMELINE" :title="t('alerts.detail.timeline')" compact />
          <p v-if="timeline.length === 0" class="pad tone-muted">{{ t('alerts.detail.timelineEmpty') }}</p>
          <NewRecords :count="timelineNew" class="new" @first="go(1)" />
          <ol class="timeline">
            <li v-for="e in timeline" :key="`${e.id}-${e.kind}`" class="entry" :data-entry="e.kind">
              <StatusDot :tone="entryTone(e)" :size="7" class="edot" />
              <span class="etime mono">{{ formatPoint(e.time, t, now) }}</span>
              <span class="etext">{{ entryText(e) }}</span>
              <span v-if="entryDetail(e)" class="edetail">{{ entryDetail(e) }}</span>
            </li>
          </ol>
          <Pager :total="timelineTotal" :page="page" :size="size" @go="go" @size="setSize" />
        </Card>
      </template>
    </StateView>

    <NModal
      v-model:show="showCustom"
      preset="card"
      :title="t('alerts.ops.customTitle')"
      :style="{ width: 'min(28.75rem, calc(100vw - 2rem))' }"
    >
      <p class="scope">{{ t('alerts.ops.scopeHint') }}</p>
      <NForm @submit.prevent>
        <NFormItem :label="t('alerts.ops.duration')">
          <NInput
            v-model:value="custom.duration"
            :placeholder="t('alerts.ops.durationHint')"
            data-silence-duration
          />
        </NFormItem>
        <NFormItem :label="t('alerts.ops.comment')">
          <NInput v-model:value="custom.comment" type="textarea" :autosize="{ minRows: 2 }" />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showCustom = false">{{ t('common.cancel') }}</NButton>
          <NButton
            type="primary"
            :loading="busy"
            data-silence-confirm
            @click="silence(normalizeDuration(custom.duration), custom.comment)"
            >{{ t('alerts.ops.silence') }}</NButton
          >
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.detail {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.pad {
  margin: 0;
  padding: 0.875rem 1.25rem 1.125rem;
}
.hint {
  padding-bottom: 0.375rem;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.reason {
  margin: 0.75rem 0 0;
  padding: 0.625rem 0.75rem;
  border: 1px solid var(--line);
  border-radius: var(--r-md);
  font-family: var(--font-sans);
  font-size: var(--fs-sm);
  color: var(--text-2);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.timeline {
  margin: 0;
  padding: 0.25rem 1.25rem 1rem;
  list-style: none;
}
.entry {
  display: grid;
  grid-template-columns: 0.75rem 9.375rem minmax(0, 1fr);
  align-items: baseline;
  gap: 2px 0.75rem;
  padding: 0.5rem 0;
  border-top: 1px solid var(--line);
}
.entry:first-child {
  border-top-color: transparent;
}
.edot {
  align-self: center;
}
.etime {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.etext {
  font-size: var(--fs-sm);
}
.edetail {
  grid-column: 3;
  font-size: var(--fs-xs);
  color: var(--text-3);
  overflow-wrap: anywhere;
}
.scope {
  margin: 0 0 0.75rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
@media (max-width: 47.9375em) {
  .pad {
    padding-inline: 1rem;
  }
  .timeline {
    padding-inline: 1rem;
  }
  .entry {
    grid-template-columns: 0.75rem minmax(0, 1fr);
  }
  .etime {
    grid-column: 2;
  }
  .etext,
  .edetail {
    grid-column: 2;
  }
}
</style>
