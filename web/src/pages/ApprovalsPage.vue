<script setup lang="ts">
// 08 待审批 (SPEC-0007 3.7): approval tickets, pending first by default,
// with a state filter. A row opens the ticket; deciding happens there,
// next to the plan. Live through approval.* events.
import { NButton, NRadioButton, NRadioGroup } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Approval } from '@/api/types'
import StateView from '@/components/StateView.vue'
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
const filter = computed({
  get: () => store.filter,
  set: (v: string) => void store.setFilter(v),
})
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

onMounted(() => void store.load())
</script>

<template>
  <div class="approvals" data-approvals-page>
    <PageHead :crumb="navCrumb(t, 'approvals')" :title="t('approvals.title')" :summary="summary">
      <template #actions>
        <NRadioGroup v-model:value="filter" size="small" data-approval-filter>
          <NRadioButton v-for="f in filters" :key="f" :value="f" :data-filter="f || 'all'">{{
            t(`approvals.filter.${f || 'all'}`)
          }}</NRadioButton>
        </NRadioGroup>
      </template>
    </PageHead>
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
      <Card :tone="store.filter === 'pending' ? 'warn' : 'default'" data-approval-list>
        <CardHead
          code="APPROVALS"
          :title="t(`approvals.filter.${store.filter || 'all'}`)"
          :tone="store.filter === 'pending' ? 'warn' : 'default'"
          compact
        >
          <span class="count mono">{{ store.items.length }}</span>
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
      <NButton v-if="store.nextCursor" class="more" @click="store.loadMore()">{{
        t('common.loadMore')
      }}</NButton>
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
.more {
  align-self: flex-start;
}
.row {
  display: grid;
  grid-template-columns: 8px minmax(0, 1fr) auto;
  gap: 14px;
  align-items: center;
  min-height: 60px;
  padding: 12px 20px;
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
  gap: 3px;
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
  gap: 3px;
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
@media (max-width: 767px) {
  .row {
    grid-template-columns: 8px minmax(0, 1fr);
    gap: 6px 12px;
    padding: 12px 16px;
  }
  .dot {
    align-self: start;
    margin-top: 6px;
  }
  .side {
    grid-column: 2;
    flex-direction: row;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 10px;
  }
  .who {
    white-space: normal;
  }
}
</style>
