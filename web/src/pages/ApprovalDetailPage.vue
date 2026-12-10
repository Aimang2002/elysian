<script setup lang="ts">
// One approval ticket (SPEC-0007 3.2, 3.7): what would run (the plan), who
// asked and why, the statements that sent it here; for a pending ticket
// the two decisions: approve (the plan is computed again first) or reject
// (a reason is optional); either one returns to the list. Live through approval.* and job events.
import { NButton, NInput, NModal, NTag, useMessage } from 'naive-ui'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'

import { ApiError } from '@/api/http'
import StateView from '@/components/StateView.vue'
import { unitRoute } from '@/router'
import { navCrumb } from '@/shell/nav'
import { useApprovalsStore } from '@/stores/approvals'
import { useAutomationStore } from '@/stores/automation'
import { useSessionStore } from '@/stores/session'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import FactList, { type Fact } from '@/ui/FactList.vue'
import Notice from '@/ui/Notice.vue'
import PageHead from '@/ui/PageHead.vue'
import StatusDot from '@/ui/StatusDot.vue'
import {
  approvalResult,
  approvalTitle,
  approvalTone,
  conditionsText,
  requesterLabel,
  resourcesText,
} from '@/utils/approvals'
import { errorMessage } from '@/utils/errors'
import { formatPoint, formatSpan, formatTime } from '@/utils/format'
import { jobActionLabel, jobErrorText } from '@/utils/messages'

const props = defineProps<{ id: string }>()
const { t, te } = useI18n()
const store = useApprovalsStore()
const automation = useAutomationStore()
const session = useSessionStore()
const message = useMessage()
const loading = ref(true)
const error = ref<unknown>(null)
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 15_000)
onBeforeUnmount(() => clearInterval(clock))

const detail = computed(() => store.byId[props.id])
const a = computed(() => detail.value?.approval)
const isUser = computed(() => session.me?.principal.kind === 'user')
const pending = computed(() => a.value?.state === 'pending')

const facts = computed<Fact[]>(() => {
  const x = a.value
  if (!x) return []
  const out: Fact[] = [
    { key: 'state', label: t('approvals.facts.state'), value: t(`approvals.states.${x.state}`), mono: false },
    {
      key: 'action',
      label: t('approvals.facts.action'),
      value: jobActionLabel(x.action, t, te),
      mono: false,
    },
    {
      key: 'targets',
      label: t('approvals.facts.targets'),
      value: (x.targets.length ? x.targets : (x.objects ?? []).map((o) => `${o.provider}/${o.name}`)).join(
        ', ',
      ),
    },
    { key: 'requester', label: t('approvals.facts.requester'), value: requesterLabel(x), mono: false },
    { key: 'chain', label: t('approvals.facts.chain'), value: x.chain.join(' → ') },
    {
      key: 'reason',
      label: t('approvals.facts.reason'),
      value: x.reason || t('approvals.noReason'),
      mono: false,
    },
    { key: 'risk', label: t('approvals.facts.risk'), value: x.risk },
    { key: 'created', label: t('approvals.facts.created'), value: formatTime(x.created_at), mono: false },
    { key: 'expires', label: t('approvals.facts.expires'), value: formatTime(x.expires_at), mono: false },
  ]
  if (x.decided_by)
    out.push({
      key: 'decided',
      label: t('approvals.facts.decided'),
      value: `${x.decided_by.name ?? x.decided_by.id} · ${formatTime(x.decided_at ?? null)}`,
      mono: false,
    })
  if (x.comment)
    out.push({ key: 'comment', label: t('approvals.facts.comment'), value: x.comment, mono: false })
  if (x.result_code)
    out.push({
      key: 'result',
      label: t('approvals.facts.result'),
      value: approvalResult(x, t, te),
      mono: false,
    })
  out.push({ key: 'hash', label: t('approvals.facts.hash'), value: x.plan_hash.slice(0, 16) })
  return out
})

const left = computed(() => {
  const x = a.value
  if (!x || x.state !== 'pending') return ''
  const s = (Date.parse(x.expires_at) - now.value) / 1000
  return s > 0 ? t('approvals.left', { span: formatSpan(s, t) }) : t('approvals.expiring')
})

async function load(): Promise<void> {
  loading.value = true
  try {
    await store.fetchOne(props.id)
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
onMounted(load)
watch(() => props.id, load)

// --- decisions ---------------------------------------------------------------
const router = useRouter()
const asking = ref<'approve' | 'reject' | null>(null)
const comment = ref('')
const deciding = ref(false)

function open(kind: 'approve' | 'reject'): void {
  comment.value = ''
  asking.value = kind
}

async function decide(): Promise<void> {
  const kind = asking.value
  if (!kind) return
  deciding.value = true
  try {
    if (kind === 'approve') {
      await store.approve(props.id, comment.value.trim() || undefined)
      message.success(t('approvals.approvedToast'))
    } else {
      await store.reject(props.id, comment.value.trim())
      message.success(t('approvals.rejectedToast'))
    }
    asking.value = null
    // The ticket is decided: back to the list (the outcome stays in the toast).
    void router.push({ name: 'approvals' })
  } catch (e) {
    asking.value = null
    if (e instanceof ApiError && e.details?.reason_code === 'plan_stale') {
      message.warning(t('approvals.staleToast'))
      void router.push({ name: 'approvals' })
    } else message.error(errorMessage(e, t, te))
  } finally {
    deciding.value = false
  }
}
</script>

<template>
  <div class="approval" data-approval-page>
    <PageHead
      :crumb="navCrumb(t, 'approvals')"
      :title="a ? approvalTitle(a, t, te) : t('approvals.detailTitle', { id })"
      :summary="a ? `${id} · ${requesterLabel(a)}` : undefined"
    >
      <template #actions>
        <RouterLink :to="{ name: 'approvals' }" class="back">{{ t('approvals.back') }}</RouterLink>
      </template>
    </PageHead>
    <StateView
      :loading="loading && !detail"
      :error="!detail ? error : null"
      :empty="!loading && !detail"
      :empty-text="t('approvals.notFound')"
      @retry="load"
    >
      <template v-if="a && detail">
        <Card v-if="pending" tone="warn" data-approval-decide>
          <CardHead code="DECIDE" :title="t('approvals.decideTitle')" tone="warn">
            <span class="left mono" data-approval-left>{{ left }}</span>
          </CardHead>
          <div class="decide">
            <p class="text">{{ t('approvals.decideText') }}</p>
            <Notice v-if="automation.paused" tone="warn" data-approval-paused>{{
              t('approvals.pausedNote')
            }}</Notice>
            <Notice v-if="!isUser" tone="info">{{ t('approvals.onlyUser') }}</Notice>
            <div class="buttons">
              <NButton
                type="primary"
                :disabled="!isUser || automation.paused"
                data-approve
                @click="open('approve')"
                >{{ t('approvals.approve') }}</NButton
              >
              <NButton type="error" ghost :disabled="!isUser" data-reject @click="open('reject')">{{
                t('approvals.reject')
              }}</NButton>
            </div>
          </div>
        </Card>
        <Card v-else-if="a.state === 'invalidated'" tone="danger" data-approval-outcome>
          <p class="outcome">
            <StatusDot :tone="approvalTone[a.state]" :size="8" />{{
              t('approvals.outcome.invalidated', { why: approvalResult(a, t, te) })
            }}
          </p>
        </Card>
        <Card v-else data-approval-outcome>
          <p class="outcome">
            <StatusDot :tone="approvalTone[a.state]" :size="8" />{{ t(`approvals.outcome.${a.state}`) }}
            <RouterLink v-if="detail.job" :to="{ name: 'job', params: { id: a.job_id } }" data-approval-job>{{
              t('approvals.viewJob')
            }}</RouterLink>
          </p>
          <p v-if="detail.job?.error" class="outcome-sub">{{ jobErrorText(detail.job, t, te) }}</p>
        </Card>

        <Card v-if="detail.exec_fields?.length" tone="danger" data-approval-exec>
          <CardHead code="EXEC" :title="t('approvals.execTitle')" tone="danger" compact />
          <p class="exec">
            {{ t('approvals.execText', { fields: detail.exec_fields.join(t('approvals.listSep')) }) }}
          </p>
        </Card>

        <Card>
          <CardHead code="TICKET" :title="t('approvals.ticket')" compact>
            <NTag
              size="small"
              :bordered="false"
              :type="a.state === 'pending' ? 'warning' : 'default'"
              data-approval-state
              >{{ t(`approvals.states.${a.state}`) }}</NTag
            >
          </CardHead>
          <div class="body"><FactList :rows="facts" /></div>
          <p v-if="a.night" class="night">{{ t('approvals.nightNote') }}</p>
        </Card>

        <Card data-approval-plan>
          <CardHead code="PLAN" :title="t('approvals.plan')" compact>
            <span v-if="a.plan?.warnings?.length" class="count">{{
              t('approvals.warnings', { n: a.plan.warnings.length })
            }}</span>
          </CardHead>
          <template v-for="(layer, li) in a.plan?.layers ?? []" :key="li">
            <div v-for="(s, si) in layer" :key="`${li}-${si}`" class="step" data-plan-step>
              <span class="mono tone-muted layer">{{ li + 1 }}</span>
              <span>{{ jobActionLabel(s.action, t, te) }}</span>
              <RouterLink v-if="s.unit" :to="unitRoute(s.unit)" class="mono">{{ s.unit }}</RouterLink>
              <span v-else-if="s.object" class="mono">{{ s.object.provider }}/{{ s.object.name }}</span>
              <span v-if="s.added" class="tone-muted">{{ t(`approvals.added.${s.added}`) }}</span>
            </div>
          </template>
          <p v-for="w in a.plan?.warnings ?? []" :key="w.code + w.unit" class="warn-line tone-warn">
            {{ w.message }}
          </p>
        </Card>

        <Card data-approval-statements>
          <CardHead code="POLICY" :title="t('approvals.statements')" compact />
          <p v-if="a.statements.length === 0" class="pad tone-muted">{{ t('approvals.noStatements') }}</p>
          <div v-for="m in a.statements" :key="m.index" class="stmt" :data-statement="m.index">
            <span class="mono idx">#{{ m.index }}</span>
            <span class="sbody">
              <span class="perms mono">{{ m.statement.permissions.join(' · ') }}</span>
              <span class="meta"
                >{{ t(`approvals.effect.${m.statement.effect}`) }} · {{ resourcesText(m.statement, t) }}</span
              >
              <span v-for="c in conditionsText(m.statement, t)" :key="c" class="meta cond">{{ c }}</span>
            </span>
          </div>
        </Card>
        <p class="foot tone-muted">
          {{ t('approvals.createdAgo', { time: formatPoint(a.created_at, t, now) }) }}
        </p>
      </template>
    </StateView>

    <NModal
      :show="asking !== null"
      preset="card"
      :title="asking === 'reject' ? t('approvals.rejectTitle') : t('approvals.approveTitle')"
      style="max-width: 28.75rem"
      @close="asking = null"
      @mask-click="asking = null"
      @esc="asking = null"
    >
      <div class="dialog" data-decide-dialog>
        <p>{{ asking === 'reject' ? t('approvals.rejectText') : t('approvals.approveText') }}</p>
        <NInput
          v-model:value="comment"
          type="textarea"
          :autosize="{ minRows: 2, maxRows: 5 }"
          :maxlength="500"
          :placeholder="
            asking === 'reject' ? t('approvals.rejectPlaceholder') : t('approvals.commentPlaceholder')
          "
          data-decide-comment
        />
        <div class="buttons end">
          <NButton @click="asking = null">{{ t('common.cancel') }}</NButton>
          <NButton
            v-if="asking === 'reject'"
            type="error"
            :loading="deciding"
            data-decide-confirm
            @click="decide"
            >{{ t('approvals.rejectConfirm') }}</NButton
          >
          <NButton v-else type="primary" :loading="deciding" data-decide-confirm @click="decide">{{
            t('approvals.approveConfirm')
          }}</NButton>
        </div>
      </div>
    </NModal>
  </div>
</template>

<style scoped>
.approval {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.back {
  font-size: var(--fs-sm);
}
.left {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.decide {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  padding: 0.875rem 1.25rem 1.125rem;
}
.text {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 0.625rem;
}
.buttons.end {
  justify-content: flex-end;
}
.outcome {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.625rem;
  margin: 0;
  padding: 0.875rem 1.25rem;
  font-weight: 600;
}
.outcome-sub {
  margin: 0;
  padding: 0 1.25rem 0.875rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.body {
  padding: 0.25rem 1.25rem 0.5rem;
}
.exec {
  margin: 0;
  padding: 0.25rem 1.25rem 0.875rem;
  font-size: var(--fs-sm);
  color: var(--danger);
}
.night,
.pad {
  margin: 0;
  padding: 0.25rem 1.25rem 0.875rem;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.count {
  font-size: var(--fs-xs);
  color: var(--warn);
}
.step {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.625rem 1.25rem;
  border-top: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.layer {
  width: 1.125rem;
}
.warn-line {
  margin: 0;
  padding: 0.5rem 1.25rem;
  border-top: 1px solid var(--line);
  font-size: var(--fs-xs);
}
.stmt {
  display: grid;
  grid-template-columns: 2.25rem minmax(0, 1fr);
  gap: 0.625rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
}
.idx {
  color: var(--accent);
  font-size: var(--fs-sm);
}
.sbody {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}
.perms {
  font-size: var(--fs-xs);
  overflow-wrap: anywhere;
}
.meta {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.cond::before {
  content: '· ';
}
.foot {
  margin: 0;
  font-size: var(--fs-xs);
}
.dialog {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}
.dialog p {
  margin: 0;
  font-size: var(--fs-sm);
}
@media (max-width: 47.9375em) {
  .decide,
  .body,
  .step,
  .stmt,
  .outcome {
    padding-inline: 1rem;
  }
  .buttons :deep(.n-button) {
    flex: 1 1 0;
    height: 2.5rem;
  }
}
</style>
