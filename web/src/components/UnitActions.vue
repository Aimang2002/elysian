<script setup lang="ts">
// Action buttons, decided only by the unit's capabilities (never by the
// provider type) and enabled according to its current state.
import { NButton, NSpace, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitAction, UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'

const props = defineProps<{ unit: UnitView; size?: 'small' | 'medium' }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()
const busy = ref<UnitAction | null>(null)

const caps = computed(() => new Set(props.unit.capabilities))
const active = computed(() =>
  ['running', 'starting', 'backoff', 'stopping'].includes(props.unit.status.phase),
)

const buttons = computed(() => {
  const out: { action: UnitAction; primary: boolean; disabled: boolean }[] = []
  const drifted = props.unit.status.sync === 'drifted'
  if (caps.value.has('start'))
    out.push({ action: 'start', primary: drifted, disabled: props.unit.status.phase === 'running' })
  if (caps.value.has('restart')) out.push({ action: 'restart', primary: false, disabled: !active.value })
  if (caps.value.has('stop'))
    out.push({
      action: 'stop',
      primary: false,
      disabled: !active.value && props.unit.status.intent === 'stopped',
    })
  return out
})

async function run(action: UnitAction): Promise<void> {
  busy.value = action
  try {
    await store.act(props.unit.id, action)
    message.success(
      t(`action.${action === 'start' ? 'started' : action === 'stop' ? 'stopped' : 'restarted'}`, {
        unit: props.unit.unit.metadata.name,
      }),
    )
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else message.error(errorMessage(e, t, te))
  } finally {
    busy.value = null
  }
}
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
      @click="run(b.action)"
    >
      {{ t(`action.${b.action}`) }}
    </NButton>
  </NSpace>
</template>
