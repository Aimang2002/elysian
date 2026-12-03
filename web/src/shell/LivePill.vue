<script setup lang="ts">
// The "实时" pill of the top bar, driven by the event stream's state: a
// green dot while live, a warn dot and "已断开" when the connection is lost.
import { NTooltip } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import StatusDot from '@/ui/StatusDot.vue'
import { useUnitsStore } from '@/stores/units'
import { formatTime } from '@/utils/format'

const store = useUnitsStore()
const { t } = useI18n()
const live = computed(() => store.connection === 'live')
</script>

<template>
  <NTooltip>
    <template #trigger>
      <span class="pill" role="status" data-live-pill :data-conn="store.connection">
        <StatusDot :tone="live ? 'ok' : 'warn'" />{{ t(`conn.pill.${store.connection}`) }}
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
.pill {
  display: inline-flex;
  align-items: center;
  gap: 0.4375rem;
  height: 1.75rem;
  padding: 0 0.625rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  font-size: var(--fs-xs);
  color: var(--text-2);
  white-space: nowrap;
}
@media (max-width: 47.9375em) {
  .pill {
    height: 1.625rem;
    gap: 0.375rem;
    padding: 0 0.5625rem;
  }
}
</style>
