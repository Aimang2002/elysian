<script setup lang="ts">
// systemd units: the generic facts plus what systemd reports about the
// unit (scope, unit file, ExecStart, Restart=, NRestarts, UnitFileState;
// SPEC-0005 3.1), the boot-mismatch banner with its two resolutions, and
// the note that unregistering leaves the unit alone. Whether the
// resolutions are offered follows the unit's capabilities (set_boot),
// never its scope; the page says once why the system does not allow a
// control on a system unit (its capability notes).
import { NButton, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import Notice from '@/ui/Notice.vue'
import FactList, { type Fact } from '@/ui/FactList.vue'
import { formatSpan } from '@/utils/format'

import GenericPanel from './GenericPanel.vue'

const props = defineProps<{ unit: UnitView }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()

const attrs = computed(() => props.unit.status.attributes ?? {})
const order = [
  'scope',
  'description',
  'fragment_path',
  'exec_start',
  'restart',
  'n_restarts',
  'unit_file_state',
  'state',
]
const uptime = computed(() =>
  props.unit.status.phase === 'running' && props.unit.status.started_at
    ? formatSpan((Date.now() - new Date(props.unit.status.started_at).getTime()) / 1000, t)
    : '',
)
const rows = computed<Fact[]>(() => {
  const out: Fact[] = order
    .filter((k) => attrs.value[k])
    .map((k) => {
      const raw = attrs.value[k]!
      const value = k === 'scope' && te(`systemd.scope.${raw}`) ? t(`systemd.scope.${raw}`) : raw
      return {
        key: k,
        label: te(`systemd.attr.${k}`) ? t(`systemd.attr.${k}`) : k,
        value,
        mono: k !== 'scope' && k !== 'description',
      }
    })
  if (uptime.value) out.push({ key: 'uptime', label: t('systemd.uptime'), value: uptime.value, mono: false })
  return out
})
const canSync = computed(() => props.unit.capabilities.includes('set_boot'))
const setting = computed(() => props.unit.status.boot_setting)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)

// Resolving a mismatch: "push" makes the unit follow the panel (enable or
// disable it), "pull" makes the panel follow the unit.
const ask = ref<'boot-push' | 'boot-pull' | null>(null)
const busy = ref(false)
const pushTo = computed(
  () => (props.unit.unit.spec.enabled ? setting.value?.on_value : setting.value?.off_value) ?? '',
)
const askText = computed(() => {
  if (!setting.value) return ''
  return ask.value === 'boot-push'
    ? t('systemd.pushText', { unit: name.value, from: setting.value.value, to: pushTo.value })
    : t('systemd.pullText', { state: setting.value.enabled ? t('common.yes') : t('common.no') })
})
async function sync(): Promise<void> {
  if (!ask.value) return
  busy.value = true
  try {
    await store.act(props.unit.id, ask.value)
    message.success(t('systemd.synced'))
    ask.value = null
  } catch (e) {
    if (!(e instanceof ApiError && e.code === 'confirmation_cancelled')) message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="systemd" data-systemd-panel>
    <Notice
      v-if="unit.status.boot_mismatch && setting && canSync"
      tone="warn"
      class="block"
      data-boot-mismatch
    >
      <div>{{ t('systemd.mismatch') }}</div>
      <div class="tone-muted small">
        {{
          t('systemd.mismatchDetail', {
            panel: unit.unit.spec.enabled ? t('common.yes') : t('common.no'),
            state: setting.value,
          })
        }}
      </div>
      <NSpace class="actions" :size="8">
        <NButton size="small" type="primary" data-boot-push @click="ask = 'boot-push'">{{
          t('systemd.push')
        }}</NButton>
        <NButton size="small" data-boot-pull @click="ask = 'boot-pull'">{{ t('systemd.pull') }}</NButton>
      </NSpace>
    </Notice>
    <GenericPanel :unit="unit" />
    <FactList :rows="rows" class="systemd-facts" />
    <p class="tone-muted small note" data-unregister-note>{{ t('systemd.unregisterNote') }}</p>

    <NModal
      :show="ask !== null"
      preset="card"
      :title="ask === 'boot-push' ? t('systemd.push') : t('systemd.pull')"
      style="max-width: 28.75rem"
      @close="ask = null"
    >
      <p data-boot-sync-dialog>{{ askText }}</p>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="ask = null">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="busy" data-boot-sync-confirm @click="sync">{{
            t('common.confirm')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.block {
  margin-bottom: 0.75rem;
}
.actions {
  margin-top: 0.5rem;
}
.small {
  font-size: 0.78125rem;
}
.note {
  margin: 0.75rem 0 0;
}
</style>
