<script setup lang="ts">
// The top bar's automation light (SPEC-0007 3.7): a pill with the switch's
// state; clicking it opens a small panel to pause (anyone allowed) or
// resume (people only, automation:resume is in the forbidden zone).
import { NButton, NInput, NPopover, useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { useAutomationStore } from '@/stores/automation'
import StatusDot from '@/ui/StatusDot.vue'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'

const store = useAutomationStore()
const { t, te } = useI18n()
const message = useMessage()
const open = ref(false)
const reason = ref('')

const label = computed(() => (store.paused ? t('automation.paused') : t('automation.running')))
const since = computed(() => {
  const s = store.state
  if (!s?.paused) return ''
  return t('automation.since', { by: s.by_name || s.by || '?', time: formatTime(s.since ?? null) })
})

async function pause(): Promise<void> {
  try {
    await store.pause(reason.value.trim() || undefined)
    reason.value = ''
    open.value = false
    message.warning(t('automation.pausedToast'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}

async function resume(): Promise<void> {
  try {
    await store.resume()
    open.value = false
    message.success(t('automation.resumedToast'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
</script>

<template>
  <NPopover
    v-if="store.state"
    v-model:show="open"
    trigger="click"
    placement="bottom-end"
    :show-arrow="false"
    raw
  >
    <template #trigger>
      <button
        type="button"
        class="light"
        :class="{ paused: store.paused }"
        :aria-label="`${t('automation.label')}：${label}`"
        :aria-expanded="open"
        data-automation-light
        :data-paused="store.paused ? 'true' : 'false'"
      >
        <StatusDot :tone="store.paused ? 'danger' : 'ok'" :size="7" />
        <span class="word">{{ t('automation.label') }}</span>
        <span class="state">{{ label }}</span>
      </button>
    </template>
    <div class="panel" data-automation-panel>
      <span class="eyebrow">{{ t('automation.eyebrow') }}</span>
      <p class="state-line"><StatusDot :tone="store.paused ? 'danger' : 'ok'" :size="7" />{{ label }}</p>
      <p class="text">{{ store.paused ? t('automation.pausedText') : t('automation.runningText') }}</p>
      <p v-if="since" class="meta">{{ since }}</p>
      <p v-if="store.paused && store.state.reason" class="meta">
        {{ t('automation.reason', { reason: store.state.reason }) }}
      </p>
      <template v-if="!store.paused">
        <NInput
          v-model:value="reason"
          size="small"
          :maxlength="500"
          :placeholder="t('automation.reasonPlaceholder')"
          data-automation-reason
        />
        <NButton type="error" ghost size="small" :loading="store.busy" data-automation-pause @click="pause">{{
          t('automation.pause')
        }}</NButton>
      </template>
      <template v-else>
        <NButton
          v-if="store.canResume"
          type="primary"
          size="small"
          :loading="store.busy"
          data-automation-resume
          @click="resume"
          >{{ t('automation.resume') }}</NButton
        >
        <p v-else class="meta">{{ t('automation.resumeOnlyUser') }}</p>
      </template>
    </div>
  </NPopover>
</template>

<style scoped>
.light {
  display: inline-flex;
  align-items: center;
  gap: 0.4375rem;
  height: 1.75rem;
  padding: 0 0.625rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-xs);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--ease),
    border-color var(--ease);
}
.light:hover {
  background: var(--hover);
}
.light:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.light.paused {
  border-color: var(--danger-line);
  background: var(--danger-soft);
  color: var(--text);
}
.word {
  color: var(--text-3);
}
.light.paused .word {
  color: var(--text-2);
}
/* Raw popover: the panel is its own opaque surface (--pop, like menus and
   dialogs), so nothing behind it shows through. */
.panel {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  width: 18.75rem;
  max-width: calc(100vw - 2rem);
  margin-top: 0.375rem;
  padding: 0.875rem 1rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--pop);
  box-shadow: var(--shadow-pop);
  color: var(--text);
}
.eyebrow {
  font-family: var(--font-mono);
  font-size: var(--fs-mono-xs);
  letter-spacing: 0.2em;
  color: var(--accent);
}
.state-line {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin: 0;
  font-weight: 600;
}
.text {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-2);
  line-height: 1.5;
}
.meta {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .light {
    height: 1.625rem;
    gap: 0.375rem;
    padding: 0 0.5625rem;
  }
  /* On a phone the pill keeps the dot and the state word. */
  .word {
    display: none;
  }
}
</style>
