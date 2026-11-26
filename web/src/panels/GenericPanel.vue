<script setup lang="ts">
// Facts every unit has, whatever its provider.
import { NCollapse, NCollapseItem, NDescriptions, NDescriptionsItem } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { formatTime, relativeTime } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'

const props = defineProps<{ unit: UnitView }>()
const { t, te } = useI18n()
const reason = computed(() => statusReasonText(s.value, t, te))
// The server's English detail, only behind a disclosure on this page.
const technical = computed(() =>
  [s.value.message, s.value.reason_params?.detail].filter((x, i, a) => x && a.indexOf(x) === i).join('\n'),
)
const s = computed(() => props.unit.status)

const exitText = computed(() => {
  const e = s.value.exit
  if (!e) return ''
  if (e.reason === 'exited') return t('detail.exit.exited', { code: e.code ?? '?' })
  if (e.reason === 'signaled') return t('detail.exit.signaled', { signal: e.signal ?? '?' })
  return t('detail.exit.unknown')
})
</script>

<template>
  <NDescriptions :column="1" label-placement="left" size="small" bordered>
    <NDescriptionsItem :label="t('detail.facts.provider')">{{ unit.unit.spec.provider }}</NDescriptionsItem>
    <NDescriptionsItem :label="t('detail.facts.enabled')">{{
      unit.unit.spec.enabled ? t('common.yes') : t('common.no')
    }}</NDescriptionsItem>
    <NDescriptionsItem :label="t('detail.facts.autoRepair')">{{
      unit.auto_repair ? t('common.yes') : t('common.no')
    }}</NDescriptionsItem>
    <NDescriptionsItem v-if="s.pid" :label="t('detail.facts.pid')">
      <span class="mono">{{ s.pid }}</span>
    </NDescriptionsItem>
    <NDescriptionsItem v-if="s.started_at" :label="t('detail.facts.startedAt')">
      {{ t('time.withRelative', { time: formatTime(s.started_at), relative: relativeTime(s.started_at) }) }}
    </NDescriptionsItem>
    <NDescriptionsItem v-if="s.adopted" :label="t('detail.facts.adopted')">{{
      t('detail.facts.adoptedYes')
    }}</NDescriptionsItem>
    <NDescriptionsItem :label="t('detail.facts.restarts')">{{ s.restarts }}</NDescriptionsItem>
    <NDescriptionsItem v-if="s.next_restart_at" :label="t('detail.facts.nextRestart')">
      {{
        t('time.withRelative', {
          time: formatTime(s.next_restart_at),
          relative: relativeTime(s.next_restart_at),
        })
      }}
    </NDescriptionsItem>
    <NDescriptionsItem v-if="exitText" :label="t('detail.facts.lastExit')">{{ exitText }}</NDescriptionsItem>
    <NDescriptionsItem v-if="s.health_message" :label="t('detail.facts.health')">{{
      s.health_message
    }}</NDescriptionsItem>
    <NDescriptionsItem v-if="reason" :label="t('detail.facts.reason')">
      <span data-status-reason>{{ reason }}</span>
      <NCollapse v-if="technical" class="tech">
        <NCollapseItem :title="t('detail.facts.technical')" name="tech">
          <pre class="mono tech-text" data-technical>{{ technical }}</pre>
        </NCollapseItem>
      </NCollapse>
    </NDescriptionsItem>
    <NDescriptionsItem v-else-if="s.message" :label="t('detail.facts.message')">{{
      s.message
    }}</NDescriptionsItem>
  </NDescriptions>
</template>

<style scoped>
.tech {
  margin-top: 4px;
}
.tech-text {
  margin: 0;
  white-space: pre-wrap;
  font-size: 12px;
}
</style>
