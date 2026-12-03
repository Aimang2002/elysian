<script setup lang="ts">
// The main status of a unit: a dot and the state word, never colour alone.
// The word and colour come from `present` (design guide section 5), the
// same as everywhere else.
import { NTooltip } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { PresentInput } from '@/status/present'
import { present } from '@/status/present'
import StatusDot from '@/ui/StatusDot.vue'

const props = defineProps<{ status: PresentInput['status']; enabled?: boolean; size?: 'small' | 'large' }>()
const { t } = useI18n()
const p = computed(() =>
  present({
    status: props.status,
    ...(props.enabled === undefined ? {} : { unit: { spec: { enabled: props.enabled } } }),
  }),
)
</script>

<template>
  <NTooltip>
    <template #trigger>
      <span class="badge" :data-state="p.key" :class="[`tone-${p.tone}`, { large: size === 'large' }]">
        <StatusDot :tone="p.tone" :size="size === 'large' ? 8 : 6" />
        <span>{{ t(p.label) }}</span>
      </span>
    </template>
    {{ t(p.hint) }}
  </NTooltip>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  gap: 0.4375rem;
  font-size: var(--fs-sm);
  white-space: nowrap;
}
.badge.tone-ok,
.badge.tone-muted,
.badge.tone-unknown {
  color: var(--text-2);
}
.large {
  font-size: var(--fs-md);
  font-weight: 600;
}
</style>
