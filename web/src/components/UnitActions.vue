<script setup lang="ts">
// Action buttons, decided only by the unit's capabilities (never by the
// provider type) and enabled according to its current state. Stop always
// asks first (with "also turn off start-on-boot"); starting a unit that
// does not start on boot offers "also turn it on".
import { NButton, NCheckbox, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitAction, UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { bootSettingLabel } from '@/utils/messages'

const props = defineProps<{ unit: UnitView; size?: 'small' | 'medium' }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()
const busy = ref<UnitAction | null>(null)
const ask = ref<'start' | 'stop' | null>(null)
const alsoBoot = ref(false)

const caps = computed(() => new Set(props.unit.capabilities))
const enabled = computed(() => props.unit.unit.spec.enabled === true)
const active = computed(() =>
  ['running', 'starting', 'backoff', 'stopping'].includes(props.unit.status.phase),
)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)
const setting = computed(() => props.unit.status.boot_setting)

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

function click(action: UnitAction): void {
  if (action === 'stop' || (action === 'start' && !enabled.value)) {
    alsoBoot.value = false
    ask.value = action
    return
  }
  void run(action, false)
}

async function run(action: UnitAction, setBoot: boolean): Promise<void> {
  ask.value = null
  busy.value = action
  try {
    await store.act(props.unit.id, action, { setBoot })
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
      :data-action="b.action"
      @click="click(b.action)"
    >
      {{ t(`action.${b.action}`) }}
    </NButton>
    <NModal
      :show="ask !== null"
      preset="card"
      :title="ask === 'stop' ? t('boot.stopTitle', { unit: name }) : t('boot.startTitle', { unit: name })"
      style="max-width: 440px"
      @close="ask = null"
    >
      <div data-action-dialog>
        <template v-if="ask === 'stop'">
          <p>{{ t('boot.stopText') }}</p>
          <NCheckbox v-if="enabled" v-model:checked="alsoBoot" data-also-boot>{{
            t('boot.alsoDisable')
          }}</NCheckbox>
          <p v-if="enabled && !alsoBoot" class="tone-muted hint">{{ t('boot.stopHeldHint') }}</p>
          <p
            v-if="enabled && alsoBoot && setting && setting.off_value !== setting.value"
            class="tone-warn hint"
            data-setting-hint
          >
            {{
              t('boot.alsoSetting', {
                kind: bootSettingLabel(setting.kind, t, te),
                from: setting.value,
                to: setting.off_value,
              })
            }}
          </p>
        </template>
        <template v-else>
          <p>{{ t('boot.startText') }}</p>
          <NCheckbox v-model:checked="alsoBoot" data-also-boot>{{ t('boot.alsoEnable') }}</NCheckbox>
          <p
            v-if="alsoBoot && setting && setting.on_value !== setting.value"
            class="tone-warn hint"
            data-setting-hint
          >
            {{
              t('boot.alsoSetting', {
                kind: bootSettingLabel(setting.kind, t, te),
                from: setting.value,
                to: setting.on_value,
              })
            }}
          </p>
        </template>
      </div>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="ask = null">{{ t('common.cancel') }}</NButton>
          <NButton
            :type="ask === 'stop' ? 'error' : 'primary'"
            data-action-confirm
            @click="ask && run(ask, alsoBoot)"
          >
            {{ ask ? t(`action.${ask}`) : '' }}
          </NButton>
        </NSpace>
      </template>
    </NModal>
  </NSpace>
</template>

<style scoped>
.hint {
  font-size: 12px;
}
</style>
