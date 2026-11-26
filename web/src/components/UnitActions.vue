<script setup lang="ts">
// Action buttons, decided only by the unit's capabilities (never by the
// provider type) and enabled according to its current state. Stop always
// asks first (with "also turn off start-on-boot"); starting a unit that
// does not start on boot offers "also turn it on".
import { NButton, NSpace } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitAction, UnitView } from '@/api/types'
import UnitActionDialog from '@/components/UnitActionDialog.vue'
import { useUnitActions } from '@/composables/useUnitActions'

const props = defineProps<{ unit: UnitView; size?: 'small' | 'medium' }>()
const { t } = useI18n()
const { busy, ask, alsoBoot, request, run } = useUnitActions(() => props.unit)

const caps = computed(() => new Set(props.unit.capabilities))
const active = computed(() =>
  ['running', 'starting', 'backoff', 'stopping'].includes(props.unit.status.phase),
)

const buttons = computed(() => {
  const out: { action: UnitAction; primary: boolean; disabled: boolean }[] = []
  const drifted = props.unit.status.sync === 'drifted'
  if (caps.value.has('start'))
    out.push({ action: 'start', primary: drifted, disabled: props.unit.status.phase === 'running' })
  if (caps.value.has('restart'))
    out.push({
      action: 'restart',
      primary: props.unit.status.restart_required === true,
      disabled: !active.value,
    })
  if (caps.value.has('stop'))
    out.push({
      action: 'stop',
      primary: false,
      disabled: !active.value && props.unit.status.intent === 'stopped',
    })
  return out
})
</script>

<template>
  <NSpace :size="6" :wrap="false" @click.stop>
    <NButton
      v-for="b in buttons"
      :key="b.action"
      :size="size ?? 'small'"
      :type="b.primary ? 'primary' : 'default'"
      :secondary="!b.primary"
      :disabled="b.disabled || busy !== null"
      :loading="busy === b.action"
      :data-action="b.action"
      @click="request(b.action)"
    >
      {{ t(`action.${b.action}`) }}
    </NButton>
    <UnitActionDialog
      v-model:also-boot="alsoBoot"
      :unit="unit"
      :ask="ask"
      @cancel="ask = null"
      @confirm="(action, setBoot) => run(action, setBoot)"
    />
  </NSpace>
</template>
