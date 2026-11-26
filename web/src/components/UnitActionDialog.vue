<script setup lang="ts">
// The confirmation of stopping a unit, or of starting one that does not
// start on boot (with the "also turn start-on-boot off / on" choice).
import { NButton, NCheckbox, NModal, NSpace } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { bootSettingLabel } from '@/utils/messages'

const props = defineProps<{ unit: UnitView; ask: 'start' | 'stop' | null }>()
const alsoBoot = defineModel<boolean>('alsoBoot', { required: true })
const emit = defineEmits<{ cancel: []; confirm: [action: 'start' | 'stop', setBoot: boolean] }>()
const { t, te } = useI18n()

const enabled = computed(() => props.unit.unit.spec.enabled === true)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)
const setting = computed(() => props.unit.status.boot_setting)
</script>

<template>
  <NModal
    :show="ask !== null"
    preset="card"
    :title="ask === 'stop' ? t('boot.stopTitle', { unit: name }) : t('boot.startTitle', { unit: name })"
    style="max-width: 440px"
    @close="emit('cancel')"
    @mask-click="emit('cancel')"
    @esc="emit('cancel')"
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
        <NButton @click="emit('cancel')">{{ t('common.cancel') }}</NButton>
        <NButton
          :type="ask === 'stop' ? 'error' : 'primary'"
          data-action-confirm
          @click="ask && emit('confirm', ask, alsoBoot)"
        >
          {{ ask ? t(`action.${ask}`) : '' }}
        </NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.hint {
  font-size: var(--fs-xs);
}
</style>
