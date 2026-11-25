<script setup lang="ts">
// The start-on-boot switch. It only changes spec.enabled (unit.enable /
// unit.disable); it never starts or stops the process.
import { NSwitch, NTooltip, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'

const props = defineProps<{ unit: UnitView; label?: boolean }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()
const busy = ref(false)
const on = computed(() => props.unit.unit.spec.enabled === true)
const allowed = computed(() => props.unit.capabilities.includes('edit'))

async function toggle(v: boolean): Promise<void> {
  busy.value = true
  try {
    await store.act(props.unit.id, v ? 'enable' : 'disable')
    message.success(v ? t('boot.on') : t('boot.off'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NTooltip>
    <template #trigger>
      <span class="boot" @click.stop>
        <NSwitch
          size="small"
          :value="on"
          :loading="busy"
          :disabled="!allowed"
          data-boot-toggle
          @update:value="toggle"
        />
        <span v-if="label" class="label">{{ t('boot.enabled') }}</span>
      </span>
    </template>
    {{ t('boot.enabledHint') }}
  </NTooltip>
</template>

<style scoped>
.boot {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
}
</style>
