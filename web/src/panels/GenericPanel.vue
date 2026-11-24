<script setup lang="ts">
// Facts every unit has, whatever its provider.
import { NDescriptions, NDescriptionsItem } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { formatTime, relativeTime } from '@/utils/format'

const props = defineProps<{ unit: UnitView }>()
const { t } = useI18n()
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
    <NDescriptionsItem v-if="s.message" :label="t('detail.facts.message')">{{ s.message }}</NDescriptionsItem>
    <NDescriptionsItem v-if="unit.unit.spec.links?.length" :label="t('detail.facts.links')">
      <a
        v-for="l in unit.unit.spec.links"
        :key="l.url"
        :href="l.url"
        target="_blank"
        rel="noopener noreferrer"
        >{{ l.title || l.url }}</a
      >
    </NDescriptionsItem>
  </NDescriptions>
</template>
