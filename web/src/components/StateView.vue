<script setup lang="ts">
// Wraps page content with the three mandatory states: loading, error and
// empty. The default slot renders when none of them applies.
import { NButton, NEmpty, NResult, NSpin } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { errorMessage } from '@/utils/errors'

const props = defineProps<{
  loading?: boolean
  error?: unknown
  empty?: boolean
  emptyText?: string
}>()
const emit = defineEmits<{ retry: [] }>()
const { t, te } = useI18n()
const message = computed(() => (props.error ? errorMessage(props.error, t, te) : ''))
</script>

<template>
  <div v-if="loading" class="state">
    <NSpin size="large" />
    <p class="tone-muted">{{ t('common.loading') }}</p>
  </div>
  <NResult v-else-if="error" status="error" :title="message" class="state">
    <template #footer>
      <NButton @click="emit('retry')">{{ t('common.retry') }}</NButton>
    </template>
  </NResult>
  <div v-else-if="empty" class="state">
    <NEmpty :description="emptyText ?? t('common.empty')">
      <template #extra><slot name="empty-extra" /></template>
    </NEmpty>
  </div>
  <slot v-else />
</template>

<style scoped>
.state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 3rem 1rem;
  gap: 0.5rem;
}
</style>
