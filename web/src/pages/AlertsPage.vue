<script setup lang="ts">
// The alert center (SPEC-0006 3.7): the current alerts grouped by severity
// (firing first, then acknowledged, then pending), the history of resolved
// ones, the active silences, and a banner when a channel keeps failing.
// Live: alert.* events reload through the alerts store.
import { NButton, NRadioButton, NRadioGroup, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import { api } from '@/api/client'
import type { Alert, Severity, Silence } from '@/api/types'
import AlertRow from '@/components/AlertRow.vue'
import NewRecords from '@/components/NewRecords.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { useAlertsStore } from '@/stores/alerts'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import Notice from '@/ui/Notice.vue'
import PageHead from '@/ui/PageHead.vue'
import { ruleLabel, severityOrder } from '@/utils/alerts'
import { errorMessage } from '@/utils/errors'
import { formatPoint } from '@/utils/format'

const { t, te } = useI18n()
const store = useAlertsStore()
const message = useMessage()
const route = useRoute()
const router = useRouter()
// The history tab is in the address bar (?tab=history) with its page.
const tab = ref<'active' | 'history'>(route.query.tab === 'history' ? 'history' : 'active')
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const stateOrder: Record<string, number> = { firing: 0, acknowledged: 1, pending: 2 }
const groups = computed(() =>
  severityOrder
    .map((sev: Severity) => ({
      sev,
      items: store.active
        .filter((a) => a.severity === sev)
        .sort(
          (a, b) =>
            (stateOrder[a.state] ?? 9) - (stateOrder[b.state] ?? 9) || b.starts_at.localeCompare(a.starts_at),
        ),
    }))
    .filter((g) => g.items.length > 0),
)
const summary = computed(() => {
  const c = store.counts
  if (c.firing + c.acknowledged + c.pending === 0) return t('alerts.summaryNone')
  return t('alerts.summary', { firing: c.firing, ack: c.acknowledged, pending: c.pending })
})

// --- history ---------------------------------------------------------------
const history = ref<Alert[]>([])
const historyTotal = ref(0)
const historyNew = ref(0)
const { page, size, offset, go, setSize, clamp } = usePager('alerts-history')
const historyLoading = ref(false)
const historyError = ref<unknown>(null)
const historyLoaded = ref(false)

async function loadHistory(): Promise<void> {
  historyLoading.value = true
  try {
    const res = await api.listAlerts({ state: 'resolved', offset: offset.value, limit: size.value })
    history.value = res.items
    historyTotal.value = res.total
    historyNew.value = 0
    clamp(res.total)
    historyError.value = null
    historyLoaded.value = true
  } catch (e) {
    historyError.value = e
  } finally {
    historyLoading.value = false
  }
}

// --- silences --------------------------------------------------------------
const silences = ref<Silence[]>([])
async function loadSilences(): Promise<void> {
  try {
    silences.value = (await api.listSilences()).items
  } catch {
    silences.value = []
  }
}
async function removeSilence(s: Silence): Promise<void> {
  try {
    await api.deleteSilence(s.id)
    message.success(t('alerts.silences.removed'))
    await Promise.all([loadSilences(), store.load()])
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
function matchText(s: Silence): string {
  const m = s.match
  const sep = t('alerts.listSep')
  const part = (label: string, list: string[]) =>
    t('alerts.matchPart', { label: t(`alerts.silences.match.${label}`), list: list.join(sep) })
  const parts: string[] = []
  if (m.units?.length) parts.push(part('units', m.units))
  if (m.providers?.length) parts.push(part('providers', m.providers))
  if (m.rules?.length)
    parts.push(
      part(
        'rules',
        m.rules.map((r) => ruleLabel(r, t, te)),
      ),
    )
  if (m.severities?.length)
    parts.push(
      part(
        'severities',
        m.severities.map((v) => t(`alerts.severity.${v}`)),
      ),
    )
  return parts.join(' · ')
}

/** On a later page: how many alerts resolved since it was loaded. */
async function countNewHistory(): Promise<void> {
  try {
    const res = await api.listAlerts({ state: 'resolved', offset: 0, limit: 1 })
    historyNew.value = Math.max(0, res.total - historyTotal.value)
  } catch {
    // The next event tries again.
  }
}
watch(
  tab,
  (v) => {
    if (v === 'history' && !historyLoaded.value) void loadHistory()
    if ((route.query.tab === 'history') !== (v === 'history'))
      void router.replace({ query: { tab: v === 'history' ? 'history' : undefined } })
  },
  { immediate: true },
)
watch([offset, size], () => {
  if (tab.value === 'history') void loadHistory()
})
watch(
  () => store.version,
  () => {
    void loadSilences()
    if (historyLoaded.value) void (page.value === 1 ? loadHistory() : countNewHistory())
  },
)
onMounted(() => {
  void store.load()
  void loadSilences()
})
</script>

<template>
  <div class="alerts" data-alerts-page>
    <PageHead :crumb="navCrumb(t, 'alerts')" :title="t('alerts.title')" :summary="summary">
      <template #actions>
        <NRadioGroup v-model:value="tab" size="small" data-alert-tabs>
          <NRadioButton value="active" data-tab-active>{{ t('alerts.tabs.active') }}</NRadioButton>
          <NRadioButton value="history" data-tab-history>{{ t('alerts.tabs.history') }}</NRadioButton>
        </NRadioGroup>
      </template>
    </PageHead>

    <Notice v-for="c in store.failingChannels" :key="c.name" tone="warn" data-channel-failing>
      {{
        t('alerts.channelFailing', {
          name: c.name,
          n: c.status.consecutive_failures,
          error: c.status.last_error ?? '',
        })
      }}
      <RouterLink :to="{ name: 'settings', hash: '#notify' }">{{ t('alerts.toSettings') }}</RouterLink>
    </Notice>

    <template v-if="tab === 'active'">
      <StateView
        :loading="!store.loaded && store.loading"
        :error="store.error"
        :empty="store.loaded && store.active.length === 0"
        :empty-text="t('alerts.empty')"
        @retry="store.load()"
      >
        <Card v-for="g in groups" :key="g.sev" :data-alert-group="g.sev">
          <CardHead
            :code="g.sev.toUpperCase()"
            :title="t(`alerts.severity.${g.sev}`)"
            :tone="g.sev === 'critical' ? 'danger' : g.sev === 'warning' ? 'warn' : 'default'"
            compact
          >
            <span class="count mono">{{ g.items.length }}</span>
          </CardHead>
          <div class="rows">
            <AlertRow v-for="a in g.items" :key="a.id" :alert="a" :now="now" />
          </div>
        </Card>
      </StateView>
      <p v-if="store.loaded && store.active.length === 0" class="hint">{{ t('alerts.emptyHint') }}</p>
    </template>

    <Card v-else data-alert-history>
      <CardHead code="HISTORY" :title="t('alerts.tabs.history')" compact />
      <StateView
        :loading="!historyLoaded && historyLoading"
        :error="historyError"
        :empty="historyLoaded && history.length === 0"
        :empty-text="t('alerts.historyEmpty')"
        @retry="loadHistory()"
      >
        <NewRecords :count="historyNew" class="new" @first="go(1)" />
        <div class="rows">
          <AlertRow v-for="a in history" :key="a.id" :alert="a" :now="now" />
        </div>
        <Pager :total="historyTotal" :page="page" :size="size" @go="go" @size="setSize" />
      </StateView>
    </Card>

    <Card data-silences>
      <CardHead code="SILENCES" :title="t('alerts.silences.title')" compact />
      <p v-if="silences.length === 0" class="pad tone-muted">{{ t('alerts.silences.empty') }}</p>
      <div v-for="s in silences" :key="s.id" class="silence" :data-silence="s.id">
        <span class="stext">
          <span>{{ matchText(s) }}</span>
          <span class="time"
            >{{ t('alerts.silences.until', { time: formatPoint(s.ends_at, t, now) }) }}
            <template v-if="s.created_by"> · {{ t('alerts.silences.by', { who: s.created_by }) }}</template>
            <template v-if="s.comment"> · {{ s.comment }}</template></span
          >
        </span>
        <NButton size="small" @click="removeSilence(s)">{{ t('alerts.silences.remove') }}</NButton>
      </div>
    </Card>
  </div>
</template>

<style scoped>
.alerts {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.rows > :first-child {
  border-top-color: transparent;
}
.count {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.hint {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.pad {
  margin: 0;
  padding: 0.875rem 1.25rem 1.125rem;
}
.silence {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
}
.stext {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  font-size: var(--fs-sm);
  overflow-wrap: anywhere;
}
.time {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .pad,
  .silence {
    padding-inline: 1rem;
  }
}
</style>
