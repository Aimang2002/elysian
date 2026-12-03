<script setup lang="ts">
// Settings › 自动处置 (SPEC-0007 3.6): the alert runbooks of notify.yaml,
// each with its switch (all off by default), what it acts on, its actions
// and its last run. Definitions are edited in notify.yaml.
import { NSwitch, useMessage } from 'naive-ui'
import { onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { Runbook } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useAlertsStore } from '@/stores/alerts'
import { useRunbooksStore } from '@/stores/runbooks'
import { useSessionStore } from '@/stores/session'
import { ruleLabel } from '@/utils/alerts'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'

const store = useRunbooksStore()
const alerts = useAlertsStore()
const session = useSessionStore()
const message = useMessage()
const { t, te } = useI18n()

function scope(b: Runbook): string {
  const sep = t('approvals.listSep')
  if (b.all) return t('runbooks.scopeAll')
  const parts: string[] = []
  if (b.units?.length) parts.push(b.units.join(sep))
  if (b.providers?.length) parts.push(t('runbooks.scopeProviders', { list: b.providers.join(sep) }))
  return parts.length ? parts.join(' · ') : t('runbooks.scopeNone')
}

function actions(b: Runbook): string {
  return b.actions
    .map((a) =>
      t('runbooks.action', {
        action: t(`runbooks.actionNames.${a.action}`),
        n: a.max_attempts ?? 1,
        wait: a.wait_before || '0s',
      }),
    )
    .join(t('approvals.listSep'))
}

function lastRun(b: Runbook): string {
  const r = b.last_run
  if (!r) return t('runbooks.never')
  const result = te(`runbooks.results.${r.result}`) ? t(`runbooks.results.${r.result}`) : r.result
  const why =
    r.reason_code && te(`policyReason.${r.reason_code}`) ? `（${t(`policyReason.${r.reason_code}`)}）` : ''
  return t('runbooks.lastRun', {
    time: formatTime(r.time),
    unit: r.unit,
    action: t(`runbooks.actionNames.${r.action}`),
    attempt: r.attempt,
    attempts: r.attempts,
    result: result + why,
  })
}

async function toggle(b: Runbook, on: boolean): Promise<void> {
  try {
    await store.setEnabled(b.name, on)
    message.success(on ? t('runbooks.enabled', { name: b.name }) : t('runbooks.disabled', { name: b.name }))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}

onMounted(() => void store.load())
watch(
  () => alerts.version,
  () => void store.load(),
)
</script>

<template>
  <div class="runbooks" data-runbook-settings>
    <p class="hint">{{ t('runbooks.hint') }}</p>
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.items.length === 0"
      :empty-text="t('runbooks.empty')"
      @retry="store.load()"
    >
      <div v-for="b in store.items" :key="b.name" class="row" :data-runbook="b.name">
        <div class="main">
          <span class="name mono">{{ b.name }}</span>
          <span class="meta">{{
            t('runbooks.rules', {
              list: b.rules.map((r) => ruleLabel(r, t, te)).join(t('approvals.listSep')),
            })
          }}</span>
          <span class="meta">{{ t('runbooks.scope', { scope: scope(b) }) }}</span>
          <span class="meta"
            >{{ actions(b) }} · {{ t('runbooks.cooldown', { d: b.cooldown_effective }) }}</span
          >
          <span class="last" data-runbook-last>{{ lastRun(b) }}</span>
          <span :id="`runbook-firing-${b.name}`" class="firing" data-runbook-firing>{{
            t('runbooks.firingNote')
          }}</span>
        </div>
        <label class="switch">
          <span class="state">{{ b.enabled ? t('runbooks.on') : t('runbooks.off') }}</span>
          <NSwitch
            :value="b.enabled"
            :loading="store.busy === b.name"
            :disabled="session.me?.principal.kind !== 'user' && session.me?.principal.kind !== 'token'"
            :aria-label="t('runbooks.toggle', { name: b.name })"
            :aria-describedby="`runbook-firing-${b.name}`"
            data-runbook-toggle
            @update:value="(v: boolean) => toggle(b, v)"
          />
        </label>
      </div>
    </StateView>
  </div>
</template>

<style scoped>
.runbooks {
  display: flex;
  flex-direction: column;
}
.firing {
  font-size: var(--fs-sm);
  color: var(--warn);
}
.hint {
  margin: 0;
  padding: 0.875rem 1.25rem;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  padding: 0.875rem 1.25rem;
  border-top: 1px solid var(--line);
}
.main {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}
.name {
  font-weight: 600;
}
.meta {
  font-size: var(--fs-xs);
  color: var(--text-2);
  overflow-wrap: anywhere;
}
.last {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.switch {
  display: flex;
  flex: none;
  align-items: center;
  gap: 0.5rem;
  font-size: var(--fs-sm);
}
.state {
  color: var(--text-2);
}
@media (max-width: 47.9375em) {
  .hint,
  .row {
    padding-inline: 1rem;
  }
  .row {
    align-items: flex-start;
  }
}
</style>
