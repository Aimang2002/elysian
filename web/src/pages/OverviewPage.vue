<script setup lang="ts">
// The one-glance page (design guide 6.2): a verdict with its readouts, the
// services that need attention with one action each, and one board per
// source (from the provider's own `display`) with a near-hour CPU curve.
import { NButton, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { BatchAction, BatchTargets, UnitView } from '@/api/types'
import BatchDialog from '@/components/BatchDialog.vue'
import StateView from '@/components/StateView.vue'
import { describeUnit } from '@/status/describe'
import { present } from '@/status/present'
import { useAlertsStore } from '@/stores/alerts'
import { useMetaStore } from '@/stores/meta'
import { useSparklinesStore } from '@/stores/sparklines'
import { useUnitsStore } from '@/stores/units'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import Colophon from '@/ui/Colophon.vue'
import PageHead from '@/ui/PageHead.vue'
import { errorMessage } from '@/utils/errors'
import { formatDuration, formatPoint, formatSpan } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'

import AccessBoard from './overview/AccessBoard.vue'
import AccessRestart from './overview/AccessRestart.vue'
import AttentionCard from './overview/AttentionCard.vue'
import HostSummary from './overview/HostSummary.vue'
import SourceBoard from './overview/SourceBoard.vue'
import StatusCard from './overview/StatusCard.vue'
import { verdictOf } from './overview/verdict'

const store = useUnitsStore()
const meta = useMetaStore()
const sparklines = useSparklinesStore()
const alerts = useAlertsStore()
const message = useMessage()
const { t, te } = useI18n()

// The near-hour curves refresh every 30 s while this page is visible.
let stopPolling: (() => void) | null = null
onMounted(() => {
  stopPolling = sparklines.watch()
  void meta.load()
})

const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => {
  clearInterval(clock)
  stopPolling?.()
})

// --- verdict -----------------------------------------------------------------

// A source that cannot be asked: its units are "unknown", and it explains
// the verdict (DEGRADED) with the cause.
const unreachable = computed(() =>
  store.unobservable.map((g) => ({
    provider: g.provider,
    units: g.units.length,
    text: statusReasonText(g.units[0]!.status, t, te),
  })),
)
const verdict = computed(() => verdictOf({ counts: store.counts, unreachable: unreachable.value }))

const providerLabel = (kind: string): string =>
  te(`providerKind.${kind}`) ? t(`providerKind.${kind}`) : kind

const sentence = computed(() => {
  const v = verdict.value
  const params: Record<string, unknown> = { count: v.sentence.count }
  if (v.kind === 'degraded')
    params.providers = unreachable.value.map((g) => providerLabel(g.provider)).join('、')
  return t(v.sentence.key, params)
})

const explain = computed(() => {
  const v = verdict.value
  const c = store.counts
  if (v.kind === 'degraded') {
    const cause = unreachable.value
      .map((g) => g.text)
      .filter(Boolean)
      .join('；')
    return c.attention > 0
      ? `${cause}。${t('overview.explain.alsoAttention', { count: c.attention })}`
      : `${cause}。`
  }
  if (v.kind === 'attention') {
    const first = store.problems[0]!
    const name = first.unit.metadata.title || first.unit.metadata.name
    const state = t(present(first).label)
    return store.problems.length === 1
      ? t('overview.explain.attentionOne', { title: name, detail: describeUnit(first, t, te) || state })
      : t('overview.explain.attentionMany', { title: name, state })
  }
  const parts = [t('overview.explain.nominal')]
  if (c.busy > 0) parts.push(t('overview.explain.busy', { count: c.busy }))
  if (c.held > 0) parts.push(t('overview.explain.held', { count: c.held }))
  return parts.join(' ')
})

// --- boards ----------------------------------------------------------------------

/** One board per provider that has units, in the order the providers declare. */
// The access path units have their own board at the top and never appear in
// the source boards (ADR-0013).
const accessUnits = computed(() => store.list.filter((u) => u.unit.spec.access_path))

const boards = computed(() => {
  const by = new Map<string, UnitView[]>()
  for (const u of store.list) {
    if (u.unit.spec.access_path) continue
    by.set(u.unit.spec.provider, [...(by.get(u.unit.spec.provider) ?? []), u])
  }
  return [...by.entries()]
    .map(([kind, units]) => ({
      display: meta.displayOf(kind),
      // A stable order, so rows do not jump around when states change.
      units: units.sort((a, b) =>
        (a.unit.metadata.title || a.unit.metadata.name).localeCompare(
          b.unit.metadata.title || b.unit.metadata.name,
        ),
      ),
    }))
    .sort((a, b) => a.display.order - b.display.order || a.display.code.localeCompare(b.display.code))
})

const startable = computed(() =>
  store.problems.filter(
    (u) =>
      !u.unit.spec.access_path &&
      u.status.sync === 'drifted' &&
      u.capabilities.includes('start') &&
      u.status.phase !== 'running',
  ),
)

// --- the line under the title: boot time, uptime and the boot result --------

const bootView = computed(() => {
  const b = store.boot
  if (!b) return null
  const parts: string[] = [t('overview.bootStarted', { time: formatPoint(b.started_at, t, now.value) })]
  const up = (now.value - new Date(b.started_at).getTime()) / 1000
  if (!b.settled_at) {
    const p = b.progress ?? { ready: 0, total: b.units?.length ?? 0 }
    return {
      kind: 'progress',
      parts,
      text: t('bootRec.inProgress', { ready: p.ready ?? 0, total: p.total ?? 0 }),
    }
  }
  const sum = b.summary
  parts.push(t('overview.bootUptime', { duration: formatSpan(up, t) }))
  if (!sum || sum.total === 0) return { kind: 'quiet', parts, text: '' }
  if (sum.not_ready > 0) return { kind: 'bad', parts, text: t('bootRec.notReady', { count: sum.not_ready }) }
  return {
    kind: 'ok',
    parts,
    text: t('bootRec.allReady', { total: sum.total, duration: formatDuration(sum.duration_seconds) }),
  }
})

const simulating = ref(false)
const askSimulate = ref(false)
async function simulate(): Promise<void> {
  simulating.value = true
  try {
    await api.simulateBoot()
    askSimulate.value = false
    message.success(t('bootRec.simulateStarted'))
    void store.refreshOverview()
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    simulating.value = false
  }
}

// --- batch operations (start all that should run; a whole source) -------------

const batch = ref<{ action: BatchAction; targets: BatchTargets; title?: string } | null>(null)
function startAll(): void {
  batch.value = { action: 'start', targets: { ids: startable.value.map((u) => u.id) } }
}
function boardAction(title: string, action: BatchAction, ids: string[]): void {
  batch.value = { action, targets: { ids }, title: `${t(`overview.board.${action}`)} · ${title}` }
}

// Restarting an access path unit always asks first: it briefly cuts the way
// in, and the dialog names the watchdog's timeout (ADR-0013 section 7).
const restartingAccess = ref<UnitView | null>(null)
function askRestartAccess(u: UnitView): void {
  restartingAccess.value = u
}

const colophon = computed(() => {
  const n = meta.nodeLine
  return ['HEARTH', n ? `${n.name} NODE` : '', meta.versionLabel].filter(Boolean).join(' · ')
})
</script>

<template>
  <div class="overview">
    <PageHead :crumb="t('overview.crumb')" :title="t('overview.title')">
      <template v-if="bootView" #summary>
        <span data-boot-summary :data-boot-kind="bootView.kind"
          >{{ bootView.parts.join(' · ') }}<template v-if="bootView.text"> · </template
          ><RouterLink
            v-if="bootView.text && store.boot"
            :to="{ name: 'boot', params: { id: store.boot.id } }"
            class="boot-text"
            :class="`boot-${bootView.kind}`"
            >{{ bootView.text }}</RouterLink
          ><span v-if="bootView.kind === 'bad'" class="hint"> · {{ t('bootRec.notReadyHint') }}</span></span
        >
      </template>
      <template v-if="store.devMode" #actions>
        <NButton size="small" data-simulate-boot @click="askSimulate = true">{{
          t('bootRec.simulate')
        }}</NButton>
      </template>
    </PageHead>

    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.counts.total === 0"
      :empty-text="t('overview.noUnits')"
      @retry="store.resync()"
    >
      <template #empty-extra>
        <span class="tone-muted">{{ t('overview.noUnitsHint') }}</span>
      </template>

      <div class="stack" :class="{ stale: store.stale }">
        <HostSummary />
        <Card v-if="store.specProblems.length" tone="warn" aria-labelledby="spec-title" data-spec-problems>
          <CardHead
            code="SPEC"
            :title="t('overview.specProblems', { count: store.specProblems.length })"
            title-id="spec-title"
            tone="warn"
            compact
          />
          <ul class="problems mono">
            <li v-for="p in store.specProblems" :key="p.file">
              {{ p.file }}: {{ p.errors[0]?.field }} {{ p.errors[0]?.message }}
            </li>
          </ul>
        </Card>

        <StatusCard
          :verdict="verdict"
          :sentence="sentence"
          :explain="explain"
          :counts="store.counts"
          :alerts="alerts.counts.firing"
        >
          <template v-if="verdict.kind === 'degraded'" #explain>
            <span class="causes"
              ><span
                v-for="g in unreachable"
                :key="g.provider"
                class="unreachable"
                :data-provider-unreachable="g.provider"
                >{{ g.text }}</span
              ></span
            ><span v-if="store.counts.attention > 0" class="also">{{
              t('overview.explain.alsoAttention', { count: store.counts.attention })
            }}</span>
          </template>
        </StatusCard>

        <AttentionCard
          v-if="store.problems.length > 0"
          :units="store.problems"
          :startable="startable.length"
          @start-all="startAll"
        />

        <AccessBoard
          v-if="accessUnits.length"
          :units="accessUnits"
          :sparks="sparklines.byUnit"
          @restart="askRestartAccess"
        />

        <div class="boards">
          <SourceBoard
            v-for="b in boards"
            :key="b.display.kind"
            :display="b.display"
            :units="b.units"
            :sparks="sparklines.byUnit"
            :now="now"
            @batch="(action, ids) => boardAction(b.display.title, action, ids)"
          />
        </div>
      </div>

      <Colophon>{{ colophon }}</Colophon>
    </StateView>

    <AccessRestart :unit="restartingAccess" @close="restartingAccess = null" />

    <BatchDialog
      v-if="batch"
      :show="batch !== null"
      :action="batch.action"
      :targets="batch.targets"
      :title="batch.title"
      @update:show="(v: boolean) => !v && (batch = null)"
    />

    <NModal
      :show="askSimulate"
      preset="card"
      :title="t('bootRec.simulate')"
      style="max-width: 28.75rem"
      @update:show="(v: boolean) => (askSimulate = v)"
    >
      <p data-simulate-dialog>{{ t('bootRec.simulateConfirm') }}</p>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="askSimulate = false">{{ t('common.cancel') }}</NButton>
          <NButton type="warning" :loading="simulating" data-simulate-confirm @click="simulate">{{
            t('bootRec.simulate')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.overview {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.stack {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.stale {
  opacity: 0.6;
}
.boards {
  display: grid;
  /* Each board is at most 28rem wide; extra width makes another column, not wider boards. */
  grid-template-columns: repeat(auto-fill, minmax(min(24rem, 100%), 28rem));
  /* Each board is as tall as its own rows; a short board does not stretch to its neighbour. */
  align-items: start;
  gap: var(--card-gap);
}
.boot-text {
  font-weight: 500;
}
.boot-bad {
  color: var(--danger);
  font-weight: 600;
}
.hint {
  color: var(--text-3);
}
.unreachable + .unreachable::before {
  content: '；';
}
/* Each cause ends its sentence; what follows starts a new one. */
.causes::after {
  content: '。';
}
.also {
  margin-left: 0.5em;
}
.problems {
  margin: 0;
  padding: 0.75rem 1.25rem 0.875rem 2.375rem;
  font-size: var(--fs-xs);
  color: var(--text-2);
}
@media (max-width: 47.9375em) {
  .overview,
  .stack {
    gap: 0.875rem;
  }
  .boards {
    grid-template-columns: minmax(0, 1fr);
    gap: 0.875rem;
  }
}
</style>
