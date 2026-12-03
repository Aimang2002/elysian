<script setup lang="ts">
// One input per command-line argument, so nothing needs quoting.
import { NButton, NIcon, NInput } from 'naive-ui'
import { AddOutline, ArrowDownOutline, ArrowUpOutline, CloseOutline } from '@vicons/ionicons5'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ value: unknown; disabled?: boolean; hints?: (string | undefined)[] }>()
const emit = defineEmits<{ update: [value: string[]] }>()
const { t } = useI18n()

function list(): string[] {
  return Array.isArray(props.value) ? props.value.map((x) => String(x)) : []
}
// Rows shown: the values, or at least one row per hint (empty rows show
// the template's example as a placeholder), or one empty row.
function rows(): string[] {
  const l = list()
  const n = Math.max(l.length, props.hints?.length ?? 0, 1)
  return Array.from({ length: n }, (_, i) => l[i] ?? '')
}
function set(i: number, v: string): void {
  const l = rows()
  l[i] = v
  while (l.length && l[l.length - 1] === '') l.pop()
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
    <div v-for="(arg, i) in rows()" :key="i" class="arg">
      <span class="idx tone-muted mono">{{ i }}</span>
      <NInput
        :value="arg"
        size="small"
        class="mono"
        :disabled="disabled"
        :placeholder="hints?.[i] ?? (i === 0 ? t('form.argProgram') : t('form.argValue'))"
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
        :disabled="disabled || i >= list().length - 1"
        :title="t('form.moveDown')"
        @click="move(i, 1)"
      >
        <template #icon><NIcon :component="ArrowDownOutline" /></template>
      </NButton>
      <NButton quaternary size="tiny" :disabled="disabled" :title="t('form.remove')" @click="remove(i)">
        <template #icon><NIcon :component="CloseOutline" /></template>
      </NButton>
    </div>
    <NButton size="small" dashed :disabled="disabled" @click="emit('update', [...rows(), ''])">
      <template #icon><NIcon :component="AddOutline" /></template>
      {{ t('form.addArg') }}
    </NButton>
  </div>
</template>

<style scoped>
.args {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  width: 100%;
}
.arg {
  display: flex;
  align-items: center;
  gap: 0.25rem;
}
.idx {
  width: 1.125rem;
  text-align: right;
  font-size: var(--fs-xs);
}
</style>
