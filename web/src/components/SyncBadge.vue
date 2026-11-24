<script setup lang="ts">
// The main status of a unit: icon + text + colour, never colour alone.
import { NIcon, NTooltip } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { Sync } from '@/api/types'
import { syncLook } from '@/utils/status'

const props = defineProps<{ sync: Sync; size?: 'small' | 'large' }>()
const { t } = useI18n()
const look = computed(() => syncLook[props.sync])
</script>

<template>
  <NTooltip>
    <template #trigger>
      <span
        class="badge"
        :class="[`tone-${look.tone}`, `badge-${look.tone}`, size === 'large' ? 'large' : '']"
      >
        <NIcon :component="look.icon" :size="size === 'large' ? 20 : 15" aria-hidden="true" />
        <span>{{ t(`sync.${sync}`) }}</span>
      </span>
    </template>
    {{ t(`syncHint.${sync}`) }}
  </NTooltip>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
  white-space: nowrap;
  border-radius: 999px;
  padding: 1px 8px 1px 6px;
}
.badge-danger {
  background: var(--ops-danger-bg);
  font-weight: 600;
}
.badge-warn {
  background: var(--ops-warn-bg);
}
.large {
  font-size: 15px;
  padding: 3px 12px 3px 8px;
}
</style>
