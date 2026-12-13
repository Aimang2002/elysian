<script setup lang="ts">
// Settings → alert rules (SPEC-0006 3.7): enabled, severity, how long the
// condition must hold, and the rule's own thresholds. Each rule saves on
// its own; the server writes the difference from the default to alerts.d.
import { NButton, NInput, NInputNumber, NSelect, NSwitch, useMessage } from 'naive-ui'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { api } from '@/api/client'
import type { AlertRule, AlertRuleUpdate, Severity } from '@/api/types'
import StateView from '@/components/StateView.vue'
import Notice from '@/ui/Notice.vue'
import { ruleLabel } from '@/utils/alerts'
import { errorMessage } from '@/utils/errors'

interface Draft {
  enabled: boolean
  severity: Severity
  for: string
  warning: number | null
  critical: number | null
  mounts: string
  ignore: string
  /** The host rules' numeric thresholds (SPEC-0008), by parameter name. */
  host: Record<string, number | null>
}

/** The numeric thresholds of the host rules, in display order, with their bounds. */
const HOST_PARAMS: Record<string, Array<{ name: string; min: number; max: number }>> = {
  host_memory_low: [
    { name: 'warning_available_percent', min: 1, max: 100 },
    { name: 'critical_available_percent', min: 1, max: 100 },
  ],
  host_cpu_saturated: [{ name: 'percent', min: 1, max: 100 }],
  gpu_overheat: [
    { name: 'warning_celsius', min: 1, max: 150 },
    { name: 'critical_celsius', min: 1, max: 150 },
  ],
  power_on_battery: [{ name: 'battery_low_percent', min: 0, max: 100 }],
}

const { t, te } = useI18n()
const message = useMessage()
const rules = ref<AlertRule[]>([])
const problems = ref<string[]>([])
const drafts = ref<Record<string, Draft>>({})
const loading = ref(false)
const loaded = ref(false)
const error = ref<unknown>(null)
const saving = ref<string | null>(null)

const severityOptions = computed(() =>
  (['info', 'warning', 'critical'] as const).map((v) => ({ value: v, label: t(`alerts.severity.${v}`) })),
)

const list = (v: unknown): string[] =>
  Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
const num = (v: unknown): number | null => (typeof v === 'number' ? v : null)
const split = (s: string): string[] =>
  s
    .split(/[,，\s]+/)
    .map((x) => x.trim())
    .filter(Boolean)

function draftOf(r: AlertRule): Draft {
  const p = r.params ?? {}
  return {
    enabled: r.enabled,
    severity: r.severity,
    for: r.for,
    warning: num(p.warning_percent),
    critical: num(p.critical_percent),
    mounts: list(p.mounts).join(', '),
    ignore: list(p.ignore_proxies).join(', '),
    host: Object.fromEntries((HOST_PARAMS[r.name] ?? []).map((x) => [x.name, num(p[x.name])])),
  }
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const r = await api.listAlertRules()
    rules.value = r.items
    problems.value = r.problems
    drafts.value = Object.fromEntries(r.items.map((x) => [x.name, draftOf(x)]))
    error.value = null
    loaded.value = true
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
onMounted(load)

function dirty(r: AlertRule): boolean {
  return JSON.stringify(drafts.value[r.name]) !== JSON.stringify(draftOf(r))
}

async function save(r: AlertRule): Promise<void> {
  const d = drafts.value[r.name]
  if (!d) return
  const body: AlertRuleUpdate = { enabled: d.enabled, severity: d.severity, for: d.for.trim() }
  if (r.name === 'disk_usage')
    body.params = { warning_percent: d.warning, critical_percent: d.critical, mounts: split(d.mounts) }
  if (r.name === 'access_path_degraded') body.params = { ignore_proxies: split(d.ignore) }
  if (HOST_PARAMS[r.name]) body.params = { ...d.host }
  saving.value = r.name
  try {
    const next = await api.putAlertRule(r.name, body)
    rules.value = rules.value.map((x) => (x.name === r.name ? next : x))
    drafts.value[r.name] = draftOf(next)
    message.success(t('notify.saved'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    saving.value = null
  }
}
</script>

<template>
  <StateView :loading="!loaded && loading" :error="error" @retry="load">
    <Notice v-for="p in problems" :key="p" tone="warn" class="problem">{{ p }}</Notice>
    <div class="rules">
      <div v-for="r in rules" :key="r.name" class="rule" :data-rule="r.name">
        <div class="head">
          <span class="name">{{ ruleLabel(r.name, t, te) }}</span>
          <span class="id mono">{{ r.name }}</span>
          <span v-if="r.not_applicable" class="na" data-rule-na>{{
            t('notify.notApplicable', { reason: t(`notify.notApplicableReason.${r.not_applicable}`) })
          }}</span>
        </div>
        <div v-if="drafts[r.name]" class="controls">
          <label class="ctl">
            <span class="lbl">{{ t('notify.ruleCols.enabled') }}</span>
            <NSwitch v-model:value="drafts[r.name]!.enabled" data-rule-enabled />
          </label>
          <label class="ctl">
            <span class="lbl">{{ t('notify.ruleCols.severity') }}</span>
            <NSelect
              v-model:value="drafts[r.name]!.severity"
              :options="severityOptions"
              size="small"
              class="sel"
              data-rule-severity
            />
          </label>
          <label class="ctl">
            <span class="lbl">{{ t('notify.ruleCols.for') }}</span>
            <NInput
              v-model:value="drafts[r.name]!.for"
              size="small"
              class="for mono"
              :placeholder="t('notify.forHint')"
              data-rule-for
            />
          </label>
          <template v-if="r.name === 'disk_usage'">
            <label class="ctl">
              <span class="lbl">{{ t('notify.params.warning_percent') }}</span>
              <NInputNumber
                v-model:value="drafts[r.name]!.warning"
                size="small"
                :min="1"
                :max="100"
                class="pct"
              />
            </label>
            <label class="ctl">
              <span class="lbl">{{ t('notify.params.critical_percent') }}</span>
              <NInputNumber
                v-model:value="drafts[r.name]!.critical"
                size="small"
                :min="1"
                :max="100"
                class="pct"
              />
            </label>
            <label class="ctl wide">
              <span class="lbl">{{ t('notify.params.mounts') }}</span>
              <NInput v-model:value="drafts[r.name]!.mounts" size="small" class="mono" />
            </label>
          </template>
          <label v-for="p in HOST_PARAMS[r.name] ?? []" :key="p.name" class="ctl" :data-rule-param="p.name">
            <span class="lbl">{{ t(`notify.params.${p.name}`) }}</span>
            <NInputNumber
              v-model:value="drafts[r.name]!.host[p.name]"
              size="small"
              :min="p.min"
              :max="p.max"
              class="pct"
            />
          </label>
          <label v-if="r.name === 'access_path_degraded'" class="ctl wide">
            <span class="lbl">{{ t('notify.params.ignore_proxies') }}</span>
            <NInput v-model:value="drafts[r.name]!.ignore" size="small" class="mono" placeholder="samba" />
          </label>
          <NButton
            size="small"
            type="primary"
            :disabled="!dirty(r)"
            :loading="saving === r.name"
            class="save"
            data-rule-save
            @click="save(r)"
            >{{ t('common.save') }}</NButton
          >
        </div>
      </div>
    </div>
  </StateView>
</template>

<style scoped>
.problem {
  margin: 0 1.25rem 0.75rem;
}
/* On a desktop the list keeps the card short and scrolls inside; a phone
   shows every rule in the page. */
@media (min-width: 48em) {
  .rules {
    max-height: min(32rem, 62vh);
    overflow-y: auto;
    overscroll-behavior: contain;
    scrollbar-width: thin;
    border-bottom: 1px solid var(--line);
  }
}
.rule {
  display: grid;
  grid-template-columns: minmax(10rem, 13.75rem) minmax(0, 1fr);
  align-items: center;
  gap: 0.5rem 1rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
}
.head {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.name {
  font-weight: 600;
}
.id {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.na {
  margin-top: 2px;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.controls {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 0.5rem 0.875rem;
}
.ctl {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}
.lbl {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.sel {
  width: 6.75rem;
}
.for {
  width: 5.625rem;
}
.pct {
  width: 6.25rem;
}
.wide {
  flex: 1 1 11.25rem;
}
.save {
  margin-left: auto;
}
@media (max-width: 47.9375em) {
  .rule {
    grid-template-columns: minmax(0, 1fr);
    padding: 0.75rem 1rem;
  }
  .problem {
    margin-inline: 1rem;
  }
}
</style>
