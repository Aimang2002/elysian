<script setup lang="ts">
// Secondary status: phase and health as icon/text pairs.
import { NIcon } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitStatus } from '@/api/types'
import { statusReasonText } from '@/utils/messages'
import { healthLook, phaseTone } from '@/status/present'

const props = defineProps<{ status: UnitStatus }>()
const { t, te } = useI18n()
const reason = computed(() => statusReasonText(props.status, t, te))
const health = computed(() => healthLook[props.status.health])
</script>

<template>
  <span class="line">
    <span :class="`tone-${phaseTone[status.phase]}`">{{ t(`phase.${status.phase}`) }}</span>
    <span v-if="reason" class="tone-warn reason" data-reason>{{ reason }}</span>
    <span v-if="status.health !== 'disabled'" class="health" :class="`tone-${health.tone}`">
      <NIcon :component="health.icon" :size="13" aria-hidden="true" />
      {{ t(`health.${status.health}`) }}
    </span>
  </span>
</template>

<style scoped>
.line {
  display: inline-flex;
  flex-wrap: wrap;
  column-gap: 10px;
  row-gap: 2px;
  max-width: 100%;
  align-items: center;
  font-size: 13px;
}
/* Phase and health may stack as two lines in a narrow cell, but a word is
   never broken. */
.line > span {
  white-space: nowrap;
}
.line > span.reason {
  min-width: 0;
  white-space: normal;
  overflow-wrap: anywhere;
}
.health {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}
</style>
