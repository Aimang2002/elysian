<script setup lang="ts">
// Secondary status: phase and health as icon/text pairs.
import { NIcon } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitStatus } from '@/api/types'
import { healthLook, phaseTone } from '@/utils/status'

const props = defineProps<{ status: UnitStatus }>()
const { t } = useI18n()
const health = computed(() => healthLook[props.status.health])
</script>

<template>
  <span class="line">
    <span :class="`tone-${phaseTone[status.phase]}`">{{ t(`phase.${status.phase}`) }}</span>
    <span v-if="status.health !== 'disabled'" class="health" :class="`tone-${health.tone}`">
      <NIcon :component="health.icon" :size="13" aria-hidden="true" />
      {{ t(`health.${status.health}`) }}
    </span>
  </span>
</template>

<style scoped>
.line {
  display: inline-flex;
  gap: 10px;
  align-items: center;
  font-size: 13px;
}
.health {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}
</style>
