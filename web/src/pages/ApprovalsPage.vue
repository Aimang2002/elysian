<script setup lang="ts">
// 08 待审批 (SPEC-0007 3.7): approval tickets, pending first by default,
// with a state filter. A row opens the ticket; deciding happens there,
// next to the plan. Live through approval.* events.
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Approval } from '@/api/types'
import NewRecords from '@/components/NewRecords.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { useApprovalsStore } from '@/stores/approvals'
import { useAutomationStore } from '@/stores/automation'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import Notice from '@/ui/Notice.vue'
import PageHead from '@/ui/PageHead.vue'
import StatusDot from '@/ui/StatusDot.vue'
import { approvalResult, approvalTitle, approvalTone, requesterLabel } from '@/utils/approvals'
import { formatPoint, formatSpan } from '@/utils/format'

const { t, te } = useI18n()
const store = useApprovalsStore()
const automation = useAutomationStore()
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 15_000)
onBeforeUnmount(() => clearInterval(clock))

const filters = ['pending', 'approved', 'rejected', 'expired', 'invalidated', ''] as const
const { page, size, offset, go, setSize, reset, clamp } = usePager('approvals')
/** A new filter starts at page 1. */
function choose(f: string): void {
  if (f === store.filter) return
  store.filter = f
  store.loaded = false
  if (page.value !== 1) reset()
  else void store.load(0, size.value)
}
watch(
  [offset, size],
  async ([o, s]) => {
    await store.load(o, s)
    clamp(store.total)
  },
  { immediate: true },
)
const summary = computed(() =>
  store.pending > 0 ? t('approvals.summary', { n: store.pending }) : t('approvals.summaryNone'),
)

/** "还剩 12 分钟" for a pending ticket, otherwise when it was decided. */
function when(a: Approval): string {
  if (a.state === 'pending') {
    const left = (Date.parse(a.expires_at) - now.value) / 1000
    return left > 0 ? t('approvals.left', { span: formatSpan(left, t) }) : t('approvals.expiring')
  }
  return formatPoint(a.decided_at ?? a.expires_at, t, now.value)
}
</script>

<template>
  <div class="approvals" data-approvals-page>
    <PageHead :crumb="navCrumb(t, 'approvals')" :title="t('approvals.title')" :summary="summary" />
    <div class="chips" role="toolbar" :aria-label="t('approvals.filterLabel')" data-approval-filter>
      <button
        v-for="f in filters"
        :key="f"
        type="button"
        class="chip"
        :class="{ on: store.filter === f }"
        :aria-pressed="store.filter === f"
        :data-filter="f || 'all'"
        @click="choose(f)"
      >
        {{ t(`approvals.filter.${f || 'all'}`) }}
      </button>
    </div>
    <Notice v-if="automation.paused && store.pending > 0" tone="warn" data-approvals-paused>{{
      t('approvals.pausedNote')
    }}</Notice>
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.items.length === 0"
      :empty-text="t(`approvals.empty.${store.filter || 'all'}`)"
      @retry="store.load()"
    >
      <NewRecords :count="store.newCount" @first="go(1)" />
      <Card :tone="store.filter === 'pending' ? 'warn' : 'default'" data-approval-list>
        <CardHead
          code="APPROVALS"
          :title="t(`approvals.filter.${store.filter || 'all'}`)"
          :tone="store.filter === 'pending' ? 'warn' : 'default'"
          compact
        >
          <span class="count mono">{{ store.total }}</span>
        </CardHead>
        <RouterLink
          v-for="a in store.items"
          :key="a.id"
          :to="{ name: 'approval', params: { id: a.id } }"
          class="row"
          :class="{ waiting: a.state === 'pending' }"
          :data-approval-row="a.id"
          :data-state="a.state"
        >
          <StatusDot :tone="approvalTone[a.state]" :size="8" class="dot" />
          <span class="main">
            <span class="what">{{ approvalTitle(a, t, te) }}</span>
            <span class="who">
              {{ requesterLabel(a) }}<template v-if="a.reason"> · {{ a.reason }}</template>
            </span>
          </span>
          <span class="side">
            <span class="state" :class="`tone-${approvalTone[a.state]}`">{{
              t(`approvals.states.${a.state}`)
            }}</span>
            <span class="time">{{ when(a) }}</span>
            <span v-if="a.result_code && a.state !== 'rejected'" class="time">{{
              approvalResult(a, t, te)
            }}</span>
          </span>
        </RouterLink>
      </Card>
      <Pager :total="store.total" :page="page" :size="size" @go="go" @size="setSize" />
    </StateView>
  </div>
</template>

<style scoped>
.approvals {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.count {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
/* The state filter: real buttons that wrap, never wider than the page. */
.chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  min-width: 0;
}
.chip {
  height: 1.875rem;
  padding: 0 0.75rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-sm);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--ease),
    color var(--ease);
}
.chip:hover {
  background: var(--hover);
}
.chip:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.chip.on {
  border-color: var(--accent-line);
  background: var(--accent-soft);
  color: var(--text);
  font-weight: 600;
}
@media (max-width: 47.9375em) {
  .chip {
    height: 2.25rem;
  }
}
.row {
  display: grid;
  grid-template-columns: 0.5rem minmax(0, 1fr) auto;
  gap: 0.875rem;
  align-items: center;
  min-height: 3.75rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
  transition: background var(--ease);
}
.row:hover {
  background: var(--hover);
  text-decoration: none;
}
.row.waiting {
  background: var(--warn-soft);
}
.row.waiting:hover {
  background: var(--hover);
}
.main {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}
.what {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.who {
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 0.1875rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.state {
  font-weight: 600;
}
.time {
  color: var(--text-3);
  font-variant-numeric: tabular-nums;
}
@media (max-width: 47.9375em) {
  .row {
    grid-template-columns: 0.5rem minmax(0, 1fr);
    gap: 0.375rem 0.75rem;
    padding: 0.75rem 1rem;
  }
  .dot {
    align-self: start;
    margin-top: 0.375rem;
  }
  .side {
    grid-column: 2;
    flex-direction: row;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem 0.625rem;
  }
  .who {
    white-space: normal;
  }
}
</style>
