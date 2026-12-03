<script setup lang="ts">
// The type-the-name dialog shown when the API answers 428
// confirmation_required (protected units).
import { NButton, NInput, NModal, NSpace } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useConfirmStore } from '@/stores/confirm'

const store = useConfirmStore()
const { t } = useI18n()
const value = ref('')
const expected = computed(() => store.required.join(','))
const matches = computed(() => {
  const got = value.value
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
    .sort()
  return got.join(',') === [...store.required].sort().join(',')
})
watch(
  () => store.open,
  (o) => {
    if (o) value.value = ''
  },
)
</script>

<template>
  <NModal
    :show="store.open"
    preset="card"
    :title="t('action.confirmTitle')"
    style="max-width: 28.75rem"
    :mask-closable="false"
    @close="store.answer(null)"
  >
    <p>{{ t('action.confirmText') }}</p>
    <p class="mono names">{{ expected }}</p>
    <NInput
      v-model:value="value"
      :placeholder="t('action.confirmPlaceholder', { names: expected })"
      :status="value && !matches ? 'error' : undefined"
      @keyup.enter="matches && store.answer(value)"
    />
    <template #footer>
      <NSpace justify="end">
        <NButton @click="store.answer(null)">{{ t('common.cancel') }}</NButton>
        <NButton type="error" :disabled="!matches" @click="store.answer(value)">{{
          t('common.confirm')
        }}</NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.names {
  font-weight: 600;
}
</style>
