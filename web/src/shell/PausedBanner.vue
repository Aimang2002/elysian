<script setup lang="ts">
// The site-wide banner while automation is paused (SPEC-0007 3.7): what it
// means, who paused it and why, and for people the way back.
import { NButton, useMessage } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useAutomationStore } from '@/stores/automation'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'

const store = useAutomationStore()
const { t, te } = useI18n()
const message = useMessage()
const by = computed(() => {
  const s = store.state
  return s ? t('automation.since', { by: s.by_name || s.by || '?', time: formatTime(s.since ?? null) }) : ''
})

async function resume(): Promise<void> {
  try {
    await store.resume()
    message.success(t('automation.resumedToast'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
</script>

<template>
  <div v-if="store.paused" class="paused" role="status" data-paused-banner>
    <div class="text">
      <strong class="head">{{ t('automation.bannerTitle') }}</strong>
      <span>{{ t('automation.bannerText') }}</span>
      <span class="meta"
        >{{ by
        }}<template v-if="store.state?.reason">
          · {{ t('automation.reason', { reason: store.state.reason }) }}</template
        ></span
      >
    </div>
    <NButton
      v-if="store.canResume"
      size="small"
      :loading="store.busy"
      class="resume"
      data-banner-resume
      @click="resume"
      >{{ t('automation.resume') }}</NButton
    >
  </div>
</template>

<style scoped>
.paused {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.625rem 1rem;
  padding: 0.75rem 1rem;
  border: 1px solid var(--danger-line);
  border-radius: var(--r-md);
  background: var(--danger-soft);
  color: var(--text);
  font-size: var(--fs-sm);
}
.text {
  display: flex;
  flex: 1 1 20rem;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.head {
  font-weight: 600;
}
.meta {
  font-size: var(--fs-xs);
  color: var(--text-2);
  overflow-wrap: anywhere;
}
@media (max-width: 47.9375em) {
  .resume {
    width: 100%;
    height: 2.5rem;
  }
}
</style>
