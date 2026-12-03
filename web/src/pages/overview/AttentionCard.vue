<script setup lang="ts">
// The "需要处理" card: the units that need attention, most severe first,
// each with its primary action. The whole card is absent when nothing needs
// attention (the page does not render it then).
import { NButton } from 'naive-ui'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'

import AttentionRow from './AttentionRow.vue'

defineProps<{ units: UnitView[]; startable: number }>()
const emit = defineEmits<{ startAll: [] }>()
const { t } = useI18n()
</script>

<template>
  <Card tone="warn" aria-labelledby="attention-title" data-attention-card>
    <CardHead :title="t('overview.attention')" title-id="attention-title" tone="warn" compact>
      <NButton v-if="startable > 1" size="small" data-start-all @click="emit('startAll')">
        {{ t('action.startProblems', { count: startable }) }}
      </NButton>
      <span class="by-severity">{{ t('overview.bySeverity') }}</span>
    </CardHead>
    <AttentionRow v-for="u in units" :key="u.id" :unit="u" />
  </Card>
</template>

<style scoped>
@media (max-width: 47.9375em) {
  /* The phone keeps the head to the title and the one button. */
  .by-severity {
    display: none;
  }
}
</style>
