<script setup lang="ts">
// The start-on-boot switch. It only changes spec.enabled (unit.enable /
// unit.disable); it never starts or stops the process.
import { NButton, NModal, NSpace, NSwitch, NTooltip, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { bootSettingLabel } from '@/utils/messages'

const props = defineProps<{ unit: UnitView; label?: boolean }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()
const busy = ref(false)
const on = computed(() => props.unit.unit.spec.enabled === true)
// A unit whose start-on-boot is the external system's setting can only
// be switched when it offers set_boot (a read-only system unit does not).
const allowed = computed(
  () =>
    props.unit.capabilities.includes('edit') &&
    !(props.unit.status.boot_setting && !props.unit.capabilities.includes('set_boot')),
)
// Turning start-on-boot off is a closing action for an access path unit
// (ADR-0013); the server decides whether this caller may, and the switch
// is not offered when it may not.
const closeBlocked = computed(() => props.unit.access !== undefined && !props.unit.access.closable)
const usable = computed(() => allowed.value && !(on.value && closeBlocked.value))

// When the provider mirrors start-on-boot into the external system (a
// container's restart policy), the switch changes that setting too: ask
// first, naming the old and the new value.
const pending = ref<boolean | null>(null)
const setting = computed(() => props.unit.status.boot_setting)
const confirmText = computed(() => {
  const s = setting.value
  if (!s || pending.value === null) return ''
  return t('boot.settingConfirm', {
    unit: props.unit.unit.metadata.title || props.unit.unit.metadata.name,
    kind: bootSettingLabel(s.kind, t, te),
    from: s.value,
    to: pending.value ? s.on_value : s.off_value,
  })
})

function onSwitch(v: boolean): void {
  const s = setting.value
  if (s && (v ? s.on_value : s.off_value) !== s.value) {
    pending.value = v
    return
  }
  void toggle(v)
}

async function confirmToggle(): Promise<void> {
  const v = pending.value
  pending.value = null
  if (v !== null) await toggle(v)
}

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
          :disabled="!usable"
          data-boot-toggle
          @update:value="onSwitch"
        />
        <span v-if="label" class="label">{{ t('boot.enabled') }}</span>
      </span>
    </template>
    {{
      on && closeBlocked
        ? t('access.blocked.lockedSwitch')
        : setting
          ? t('boot.enabledHintSetting', { kind: bootSettingLabel(setting.kind, t, te) })
          : t('boot.enabledHint')
    }}
  </NTooltip>
  <NModal
    :show="pending !== null"
    preset="card"
    :title="t('boot.settingTitle')"
    style="max-width: 28.75rem"
    @close="pending = null"
  >
    <p data-boot-confirm-dialog>{{ confirmText }}</p>
    <template #footer>
      <NSpace justify="end">
        <NButton @click="pending = null">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" data-boot-confirm @click="confirmToggle">{{ t('common.confirm') }}</NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.boot {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  font-size: var(--fs-sm);
}
</style>
