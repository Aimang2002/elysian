<script setup lang="ts">
import { NIcon, NTooltip } from 'naive-ui'
import { CloudDoneOutline, CloudOfflineOutline } from '@vicons/ionicons5'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useUnitsStore } from '@/stores/units'
import { formatTime } from '@/utils/format'

const store = useUnitsStore()
const { t } = useI18n()
const live = computed(() => store.connection === 'live')
</script>

<template>
  <NTooltip>
    <template #trigger>
      <span class="conn" :class="live ? 'tone-ok' : 'tone-danger'" role="status">
        <NIcon :component="live ? CloudDoneOutline : CloudOfflineOutline" :size="18" aria-hidden="true" />
        <span class="label">{{ t(`conn.${store.connection}`) }}</span>
      </span>
    </template>
    {{
      t('conn.lastSync', {
        time: formatTime(store.lastSync ? new Date(store.lastSync).toISOString() : null) || t('time.never'),
      })
    }}
  </NTooltip>
</template>

<style scoped>
.conn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
}
@media (max-width: 640px) {
  .conn.tone-ok .label {
    display: none;
  }
}
</style>
