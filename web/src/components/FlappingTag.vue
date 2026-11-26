<script setup lang="ts">
// "频繁重启：10 分钟内 N 次" — shown whatever the unit's current phase, so a
// crash loop never looks fine between two crashes.
import { NTag } from 'naive-ui'
import { useI18n } from 'vue-i18n'

import type { UnitStatus } from '@/api/types'

defineProps<{ status: Pick<UnitStatus, 'flapping' | 'recent_restarts' | 'restart_window_seconds'> }>()
const { t } = useI18n()
</script>

<template>
  <NTag v-if="status.flapping" size="small" type="warning" :bordered="false" data-flapping>{{
    t('flapping.label', {
      minutes: Math.round((status.restart_window_seconds ?? 600) / 60),
      count: status.recent_restarts ?? 0,
    })
  }}</NTag>
</template>
