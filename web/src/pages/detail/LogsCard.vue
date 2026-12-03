<script setup lang="ts">
// The logs card (design guide 6.4): tabs for the log, the events and the
// read-only configuration in the head, and on the log tab the follow
// indicator and the pause control. The log itself is the terminal panel.
// `focusLogs` brings the card into view and focuses it (the overview's
// "查看日志" link opens the page with #logs).
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import EventTimeline from '@/components/EventTimeline.vue'
import LogViewer from '@/components/LogViewer.vue'
import YamlView from '@/components/YamlView.vue'
import { useLogsStore } from '@/stores/logs'
import Card from '@/ui/Card.vue'

const props = defineProps<{ unit: UnitView }>()
const { t } = useI18n()
const logs = useLogsStore()

type Tab = 'logs' | 'events' | 'config'
const hasLogs = computed(() => props.unit.capabilities.includes('logs'))
const tabs = computed<Tab[]>(() => (hasLogs.value ? ['logs', 'events', 'config'] : ['events', 'config']))
const tab = ref<Tab>(hasLogs.value ? 'logs' : 'events')
watch(hasLogs, (v) => {
  if (!v && tab.value === 'logs') tab.value = 'events'
})

const st = computed(() => logs.byUnit[props.unit.id])
const paused = computed(() => st.value?.paused === true)
// The follow indicator: live and following, paused, or without a connection.
const indicator = computed(() => {
  if (paused.value) return { text: '● PAUSED', cls: 'warn' }
  if (st.value?.status === 'live') return { text: '● FOLLOW', cls: 'ok' }
  return { text: '● OFFLINE', cls: 'off' }
})

const card = ref<HTMLElement | null>(null)
async function focusLogs(): Promise<void> {
  if (hasLogs.value) tab.value = 'logs'
  await nextTick()
  card.value?.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
  card.value?.focus({ preventScroll: true })
}
defineExpose({ focusLogs })
</script>

<template>
  <Card class="logs-card" :aria-label="t('detail.logsCard')" data-logs-card>
    <div id="logs" ref="card" class="body" tabindex="-1">
      <div class="head">
        <div class="tabs" role="tablist" :aria-label="t('detail.logsCard')">
          <button
            v-for="x in tabs"
            :key="x"
            type="button"
            role="tab"
            class="tab"
            :class="{ on: tab === x }"
            :aria-selected="tab === x"
            :data-tab="x"
            @click="tab = x"
          >
            {{ t(`detail.tabs.${x}`) }}
          </button>
        </div>
        <div v-if="tab === 'logs'" class="live">
          <span class="indicator" :class="indicator.cls" data-follow-indicator>{{ indicator.text }}</span>
          <button
            type="button"
            class="pause"
            :aria-pressed="paused"
            data-log-pause
            @click="logs.setPaused(unit.id, !paused)"
          >
            {{ paused ? t('logs.resume') : t('logs.pause') }}
          </button>
        </div>
      </div>
      <LogViewer v-if="tab === 'logs'" :key="unit.id" :unit-id="unit.id" />
      <div v-else-if="tab === 'events'" class="pad"><EventTimeline :key="unit.id" :unit-id="unit.id" /></div>
      <div v-else class="pad">
        <p class="hint">{{ t('config.hint') }}</p>
        <YamlView :value="unit.unit" />
      </div>
    </div>
  </Card>
</template>

<style scoped>
.body {
  outline: none;
}
.body:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
.head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.25rem 0.75rem;
  padding: 0.5rem 0.75rem;
  border-bottom: 1px solid var(--line);
}
.tabs {
  display: flex;
  gap: 0.25rem;
}
.tab {
  height: 1.875rem;
  padding: 0 0.75rem;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-sm);
  cursor: pointer;
}
.tab.on {
  background: var(--accent-soft);
  color: var(--text);
  font-weight: 600;
}
.live {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  margin-left: auto;
}
.indicator {
  font-family: var(--font-mono);
  font-size: var(--fs-eyebrow);
  letter-spacing: 0.2em;
}
.indicator.ok {
  color: var(--ok);
}
.indicator.warn {
  color: var(--warn);
}
.indicator.off {
  color: var(--text-3);
}
.pause {
  height: 1.75rem;
  padding: 0 0.75rem;
  border: 1px solid var(--line-strong);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: var(--fs-xs);
  cursor: pointer;
}
.pad {
  padding: 0.875rem 1rem;
}
.hint {
  margin: 0 0 0.5rem;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .tab {
    height: 2.25rem;
  }
  .pause {
    height: 2.25rem;
  }
}
</style>
