<script setup lang="ts">
// Restarting an access path unit (ADR-0013 section 7): the confirmation
// says the way in drops for a moment and names the watchdog's timeout. The
// job itself is atomic on the server (stop, start, wait for recovery), so
// nothing here depends on the browser staying open.
import { NButton, NModal, NSpace, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import Notice from '@/ui/Notice.vue'
import { errorMessage } from '@/utils/errors'

const props = defineProps<{ unit: UnitView | null }>()
const emit = defineEmits<{ close: [] }>()
const { t, te } = useI18n()
const message = useMessage()
const store = useUnitsStore()
const busy = ref(false)
const error = ref('')

const name = computed(() => props.unit?.unit.metadata.title || props.unit?.unit.metadata.name || '')
// The watchdog's budget comes from the server (policy), not from a guess.
const timeout = computed(() => t('access.watchdogTimeout'))

async function restart(): Promise<void> {
  const u = props.unit
  if (!u) return
  busy.value = true
  error.value = ''
  try {
    await store.act(u.id, 'restart', { confirm: [u.unit.metadata.name] })
    message.success(t('access.restartSubmitted', { unit: name.value }))
    emit('close')
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else error.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NModal
    :show="unit !== null"
    preset="card"
    :title="t('access.restartTitle', { unit: name })"
    :style="{ width: 'min(32.5rem, calc(100vw - 2rem))' }"
    @update:show="(v: boolean) => !v && emit('close')"
  >
    <div class="body" data-access-restart-dialog>
      <Notice tone="warn">{{ t('access.restartWarn', { timeout }) }}</Notice>
      <p class="hint">{{ t('access.restartHint') }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </div>
    <template #footer>
      <NSpace justify="end">
        <NButton @click="emit('close')">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" :loading="busy" data-access-restart-confirm @click="restart">
          {{ t('access.restart') }}
        </NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.body {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}
.hint {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.error {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--danger);
}
</style>
