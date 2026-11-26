<script setup lang="ts">
// Docker containers: the generic facts plus what Docker reports about the
// container (attributes, never its environment), the boot-mismatch banner
// with its two resolutions, and the note that unregistering leaves the
// container alone.
import { NAlert, NButton, NDescriptions, NDescriptionsItem, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { formatDuration, formatTime } from '@/utils/format'

import GenericPanel from './GenericPanel.vue'

const props = defineProps<{ unit: UnitView }>()
const store = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()

const attrs = computed(() => props.unit.status.attributes ?? {})
const order = ['image', 'container_id', 'created', 'restart_policy', 'network_mode', 'ports', 'log_driver']
const rows = computed(() =>
  order
    .filter((k) => attrs.value[k])
    .map((k) => ({
      key: k,
      label: te(`docker.attr.${k}`) ? t(`docker.attr.${k}`) : k,
      value: k === 'created' ? formatTime(attrs.value[k]) : attrs.value[k]!,
    })),
)
const uptime = computed(() =>
  props.unit.status.phase === 'running' && props.unit.status.started_at
    ? formatDuration((Date.now() - new Date(props.unit.status.started_at).getTime()) / 1000)
    : '',
)
const setting = computed(() => props.unit.status.boot_setting)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)

// Resolving a mismatch: "push" makes the container follow the panel,
// "pull" makes the panel follow the container. Each changes one side.
const ask = ref<'boot-push' | 'boot-pull' | null>(null)
const busy = ref(false)
const pushTo = computed(
  () => (props.unit.unit.spec.enabled ? setting.value?.on_value : setting.value?.off_value) ?? '',
)
const askText = computed(() => {
  if (!setting.value) return ''
  return ask.value === 'boot-push'
    ? t('docker.pushText', { unit: name.value, from: setting.value.value, to: pushTo.value })
    : t('docker.pullText', { state: setting.value.enabled ? t('common.yes') : t('common.no') })
})
async function sync(): Promise<void> {
  if (!ask.value) return
  busy.value = true
  try {
    await store.act(props.unit.id, ask.value)
    message.success(t('docker.synced'))
    ask.value = null
  } catch (e) {
    if (!(e instanceof ApiError && e.code === 'confirmation_cancelled')) message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="docker" data-docker-panel>
    <NAlert
      v-if="unit.status.boot_mismatch && setting"
      type="warning"
      :show-icon="true"
      class="block"
      data-boot-mismatch
    >
      <div>{{ t('docker.mismatch') }}</div>
      <div class="tone-muted small">
        {{
          t('docker.mismatchDetail', {
            panel: unit.unit.spec.enabled ? t('common.yes') : t('common.no'),
            policy: setting.value,
          })
        }}
      </div>
      <NSpace class="actions" :size="8">
        <NButton size="small" type="primary" data-boot-push @click="ask = 'boot-push'">{{
          t('docker.push')
        }}</NButton>
        <NButton size="small" data-boot-pull @click="ask = 'boot-pull'">{{ t('docker.pull') }}</NButton>
      </NSpace>
    </NAlert>
    <GenericPanel :unit="unit" />
    <h3 class="sub">{{ t('docker.title') }}</h3>
    <NDescriptions :column="1" label-placement="left" size="small" bordered>
      <NDescriptionsItem v-for="r in rows" :key="r.key" :label="r.label">
        <span :class="{ mono: r.key !== 'created' }" :data-attr="r.key">{{ r.value }}</span>
      </NDescriptionsItem>
      <NDescriptionsItem v-if="uptime" :label="t('docker.uptime')">{{ uptime }}</NDescriptionsItem>
    </NDescriptions>
    <p class="tone-muted small note" data-unregister-note>{{ t('docker.unregisterNote') }}</p>

    <NModal
      :show="ask !== null"
      preset="card"
      :title="ask === 'boot-push' ? t('docker.push') : t('docker.pull')"
      style="max-width: 460px"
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
  margin-bottom: 12px;
}
.actions {
  margin-top: 8px;
}
.sub {
  font-size: 14px;
  margin: 14px 0 6px;
}
.small {
  font-size: 12.5px;
}
.note {
  margin: 10px 0 0;
}
</style>
