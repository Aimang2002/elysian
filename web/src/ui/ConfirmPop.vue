<script setup lang="ts">
// An inline confirmation next to its trigger (delete, revoke): an opaque
// --pop panel with real 取消 / 确认 buttons. Opening moves the focus to
// 取消, Escape cancels, and closing gives the focus back to the trigger.
import { NButton, NPopover } from 'naive-ui'
import { nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(defineProps<{ text: string; confirmText?: string; danger?: boolean }>(), {
  confirmText: undefined,
  danger: true,
})
const emit = defineEmits<{ confirm: [] }>()
const { t } = useI18n()
const show = ref(false)
const panel = ref<HTMLElement | null>(null)
let returnTo: HTMLElement | null = null

watch(show, async (open) => {
  if (open) {
    returnTo = document.activeElement instanceof HTMLElement ? document.activeElement : null
    await nextTick()
    panel.value?.querySelector<HTMLButtonElement>('[data-confirm-cancel]')?.focus()
  } else {
    const el = returnTo
    returnTo = null
    await nextTick()
    el?.focus()
  }
})

function cancel(): void {
  show.value = false
}
function confirm(): void {
  show.value = false
  emit('confirm')
}
function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.stopPropagation()
    cancel()
  }
}
</script>

<template>
  <NPopover v-model:show="show" trigger="click" placement="bottom-end" :show-arrow="false" raw>
    <template #trigger><slot name="trigger" /></template>
    <div ref="panel" class="confirm" role="dialog" :aria-label="props.text" data-confirm-pop @keydown="onKey">
      <p class="text">{{ props.text }}</p>
      <div class="buttons">
        <NButton size="small" data-confirm-cancel @click="cancel">{{ t('common.cancel') }}</NButton>
        <NButton size="small" :type="props.danger ? 'error' : 'primary'" data-confirm-ok @click="confirm">{{
          props.confirmText ?? t('common.confirm')
        }}</NButton>
      </div>
    </div>
  </NPopover>
</template>

<style scoped>
.confirm {
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: max-content;
  max-width: min(320px, calc(100vw - 32px));
  margin-top: 6px;
  padding: 12px 14px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--pop);
  box-shadow: var(--shadow-pop);
  color: var(--text);
}
.text {
  margin: 0;
  font-size: var(--fs-sm);
  line-height: 1.5;
}
.buttons {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
