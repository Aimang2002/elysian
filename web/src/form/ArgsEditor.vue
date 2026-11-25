<script setup lang="ts">
// One input per command-line argument, so nothing needs quoting.
import { NButton, NIcon, NInput } from 'naive-ui'
import { AddOutline, ArrowDownOutline, ArrowUpOutline, CloseOutline } from '@vicons/ionicons5'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ value: unknown; disabled?: boolean }>()
const emit = defineEmits<{ update: [value: string[]] }>()
const { t } = useI18n()

function list(): string[] {
  return Array.isArray(props.value) ? props.value.map((x) => String(x)) : []
}
function set(i: number, v: string): void {
  const l = list()
  l[i] = v
  emit('update', l)
}
function remove(i: number): void {
  const l = list()
  l.splice(i, 1)
  emit('update', l)
}
function move(i: number, d: number): void {
  const l = list()
  const j = i + d
  if (j < 0 || j >= l.length) return
  ;[l[i], l[j]] = [l[j]!, l[i]!]
  emit('update', l)
}
</script>

<template>
  <div class="args">
    <div v-for="(arg, i) in list()" :key="i" class="arg">
      <span class="idx tone-muted mono">{{ i }}</span>
      <NInput
        :value="arg"
        size="small"
        class="mono"
        :disabled="disabled"
        :placeholder="i === 0 ? t('form.argProgram') : t('form.argValue')"
        :data-arg="i"
        @update:value="(v: string) => set(i, v)"
      />
      <NButton
        quaternary
        size="tiny"
        :disabled="disabled || i === 0"
        :title="t('form.moveUp')"
        @click="move(i, -1)"
      >
        <template #icon><NIcon :component="ArrowUpOutline" /></template>
      </NButton>
      <NButton
        quaternary
        size="tiny"
        :disabled="disabled || i === list().length - 1"
        :title="t('form.moveDown')"
        @click="move(i, 1)"
      >
        <template #icon><NIcon :component="ArrowDownOutline" /></template>
      </NButton>
      <NButton quaternary size="tiny" :disabled="disabled" :title="t('form.remove')" @click="remove(i)">
        <template #icon><NIcon :component="CloseOutline" /></template>
      </NButton>
    </div>
    <NButton size="small" dashed :disabled="disabled" @click="emit('update', [...list(), ''])">
      <template #icon><NIcon :component="AddOutline" /></template>
      {{ t('form.addArg') }}
    </NButton>
  </div>
</template>

<style scoped>
.args {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
}
.arg {
  display: flex;
  align-items: center;
  gap: 4px;
}
.idx {
  width: 18px;
  text-align: right;
  font-size: 12px;
}
</style>
