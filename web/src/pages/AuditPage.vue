<script setup lang="ts">
// 09 审计 (SPEC-0007 3.7): who did what, newest first, filtered by a member
// of the principal chain ("what did this AI do"), with the statements
// that decided, the plan hash and the approver of each record.
import { NButton, NInput, NTag } from 'naive-ui'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { api } from '@/api/client'
import type { Agent, AuditEntry } from '@/api/types'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { useSessionStore } from '@/stores/session'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import PageHead from '@/ui/PageHead.vue'
import { formatTime, unitName } from '@/utils/format'
import { jobActionLabel } from '@/utils/messages'

const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const items = ref<AuditEntry[]>([])
const total = ref(0)
const loading = ref(false)
const loaded = ref(false)
const error = ref<unknown>(null)
const chain = ref(typeof route.query.chain === 'string' ? route.query.chain : '')
const agents = ref<Agent[]>([])

const { page, size, offset, go, setSize, reset, clamp } = usePager('audit')

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await api.listAudit({
      chain: chain.value.trim() || undefined,
      offset: offset.value,
      limit: size.value,
    })
    items.value = res.items
    total.value = res.total
    clamp(res.total)
    error.value = null
    loaded.value = true
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}

/** A new chain filter starts at page 1. */
function apply(value: string): void {
  chain.value = value
  const query = { ...route.query, chain: value || undefined }
  if (page.value !== 1) reset(query)
  else {
    void router.replace({ query })
    void load()
  }
}
watch([offset, size], () => void load())

const chainOf = (e: AuditEntry): string[] => e.principal.chain ?? [`${e.principal.kind}:${e.principal.id}`]
/** "user:admin" for "user:u_6f14…": the display name from the record (or the agent list), the id on hover. */
function chainLabel(link: string, e?: AuditEntry): string {
  const kind = link.split(':')[0]
  const name = e?.chain_names?.[link] ?? agents.value.find((x) => `agent:${x.id}` === link)?.name
  return name ? `${kind}:${name}` : link
}

/** What an entry's details say about the decision, the plan and the approver. */
function facts(e: AuditEntry): { key: string; label: string; value: string }[] {
  const d = (e.details ?? {}) as Record<string, unknown>
  const out: { key: string; label: string; value: string }[] = []
  const add = (key: string, value: unknown) => {
    if (value === undefined || value === null || value === '') return
    out.push({
      key,
      label: t(`audit.facts.${key}`),
      value: Array.isArray(value) ? value.join(', ') : String(value),
    })
  }
  add('statements', Array.isArray(d.statements) ? (d.statements as number[]).map((n) => `#${n}`) : undefined)
  add('plan_hash', typeof d.plan_hash === 'string' ? d.plan_hash.slice(0, 16) : undefined)
  add('approval_id', d.approval_id)
  add('approved_by', d.approved_by)
  add('rejected_by', d.rejected_by)
  add(
    'reason_code',
    typeof d.reason_code === 'string' && te(`policyReason.${d.reason_code}`)
      ? t(`policyReason.${d.reason_code}`)
      : d.reason_code,
  )
  add('policy_reason', d.policy_reason)
  return out
}

const actionText = (a: string): string => (a.includes('.') ? jobActionLabel(a, t, te) : a)
const decisionType = (d?: string) =>
  d === 'deny' ? 'error' : d === 'require_approval' ? 'warning' : 'default'
const isUser = computed(() => session.me?.principal.kind === 'user')

onMounted(async () => {
  void load()
  if (isUser.value) {
    try {
      agents.value = (await api.listAgents()).items
    } catch {
      agents.value = []
    }
  }
})
</script>

<template>
  <div class="audit" data-audit-page>
    <PageHead :crumb="navCrumb(t, 'audit')" :title="t('audit.title')" :summary="t('audit.intro')" />
    <Card>
      <div class="filter">
        <NInput
          v-model:value="chain"
          clearable
          :placeholder="t('audit.chainPlaceholder')"
          data-audit-chain
          @keyup.enter="apply(chain)"
          @clear="apply('')"
        />
        <NButton data-audit-apply @click="apply(chain)">{{ t('audit.filter') }}</NButton>
      </div>
      <div v-if="agents.length" class="chips" role="toolbar" :aria-label="t('audit.byAgent')">
        <button
          v-for="a in agents"
          :key="a.id"
          type="button"
          class="chip"
          :class="{ on: chain === `agent:${a.id}` }"
          :aria-pressed="chain === `agent:${a.id}`"
          :data-audit-agent="a.name"
          @click="apply(chain === `agent:${a.id}` ? '' : `agent:${a.id}`)"
        >
          {{ a.name }}
        </button>
      </div>
    </Card>
    <StateView
      :loading="!loaded && loading"
      :error="!loaded ? error : null"
      :empty="loaded && items.length === 0"
      :empty-text="t('audit.empty')"
      @retry="load()"
    >
      <Card data-audit-list>
        <CardHead
          code="AUDIT"
          :title="chain ? t('audit.filtered', { chain: chainLabel(chain) }) : t('audit.all')"
          compact
        />
        <details v-for="e in items" :key="e.id" class="entry" :data-audit-entry="e.id">
          <summary class="line">
            <span class="time mono">{{ formatTime(e.time) }}</span>
            <span class="what">
              <span class="action">{{ actionText(e.action) }}</span>
              <span v-if="e.targets?.length" class="targets mono">{{
                e.targets.map(unitName).join(', ')
              }}</span>
            </span>
            <span class="who" data-audit-chain-label>
              <template v-for="(link, i) in chainOf(e)" :key="link"
                ><span v-if="i > 0" class="arrow" aria-hidden="true">{{ t('audit.arrow') }}</span
                ><span class="mono" :title="link">{{ chainLabel(link, e) }}</span></template
              >
            </span>
            <span class="result">
              <NTag v-if="e.decision" size="small" :bordered="false" :type="decisionType(e.decision)">{{
                t(`audit.decision.${e.decision}`)
              }}</NTag>
              <span class="res">{{ e.result }}</span>
            </span>
          </summary>
          <dl class="facts">
            <div v-if="e.reason">
              <dt>{{ t('audit.facts.reason') }}</dt>
              <dd>{{ e.reason }}</dd>
            </div>
            <div v-for="f in facts(e)" :key="f.key" :data-audit-fact="f.key">
              <dt>{{ f.label }}</dt>
              <dd class="mono">{{ f.value }}</dd>
            </div>
            <div v-if="e.job_id">
              <dt>{{ t('audit.facts.job') }}</dt>
              <dd>
                <RouterLink :to="{ name: 'job', params: { id: e.job_id } }" class="mono">{{
                  e.job_id
                }}</RouterLink>
              </dd>
            </div>
          </dl>
        </details>
      </Card>
      <Pager :total="total" :page="page" :size="size" @go="go" @size="setSize" />
    </StateView>
  </div>
</template>

<style scoped>
.audit {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.filter {
  display: flex;
  gap: 0.625rem;
  padding: 0.875rem 1.25rem;
}
.chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  padding: 0 1.25rem 0.875rem;
}
.chip {
  height: 1.875rem;
  padding: 0 0.75rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  background: transparent;
  color: var(--text-2);
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  cursor: pointer;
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
}
.entry {
  border-top: 1px solid var(--line);
}
.line {
  display: grid;
  grid-template-columns: 9.375rem minmax(0, 1.2fr) minmax(0, 1.4fr) auto;
  gap: 0.375rem 1rem;
  align-items: center;
  padding: 0.75rem 1.25rem;
  cursor: pointer;
  list-style: none;
}
.line::-webkit-details-marker {
  display: none;
}
.line:hover {
  background: var(--hover);
}
.line:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
.time {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.what {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.action {
  font-weight: 600;
}
.targets,
.who {
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.who {
  color: var(--text-2);
}
.arrow {
  margin: 0 0.25rem;
  color: var(--text-3);
}
.result {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.res {
  color: var(--text-3);
}
.facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(12.5rem, 1fr));
  gap: 0.5rem 1rem;
  margin: 0;
  padding: 0.25rem 1.25rem 0.875rem;
}
.facts dt {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.facts dd {
  margin: 2px 0 0;
  font-size: var(--fs-sm);
  overflow-wrap: anywhere;
}
@media (max-width: 74.9375em) {
  .line {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  .time {
    grid-column: 1 / -1;
  }
  .who {
    grid-column: 1 / -1;
    white-space: normal;
  }
}
@media (max-width: 47.9375em) {
  .filter,
  .line,
  .facts {
    padding-inline: 1rem;
  }
  .chips {
    padding-inline: 1rem;
  }
}
</style>
