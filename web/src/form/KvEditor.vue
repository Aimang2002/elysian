<script setup lang="ts">
// Key/value pairs (environment variables). Rows keep their order while
// editing; empty keys are dropped from the value.
import { NButton, NIcon, NInput } from 'naive-ui'
import { AddOutline, CloseOutline } from '@vicons/ionicons5'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ value: unknown; disabled?: boolean }>()
const emit = defineEmits<{ update: [value: Record<string, string> | undefined] }>()
const { t } = useI18n()

type Row = { k: string; v: string }
function fromValue(v: unknown): Row[] {
  if (typeof v !== 'object' || v === null || Array.isArray(v)) return []
  return Object.entries(v as Record<string, unknown>).map(([k, val]) => ({
    k,
    v: val === null || val === undefined ? '' : String(val),
  }))
}
const rows = ref<Row[]>(fromValue(props.value))
let own = false
watch(
  () => props.value,
  (v) => {
    if (own) {
      own = false
      return
    }
    rows.value = fromValue(v)
  },
)

function emitRows(): void {
  const out: Record<string, string> = {}
  for (const r of rows.value) if (r.k.trim()) out[r.k.trim()] = r.v
  own = true
  emit('update', Object.keys(out).length ? out : undefined)
}
function set(i: number, field: keyof Row, v: string): void {
  const r = rows.value[i]
  if (!r) return
  r[field] = v
  emitRows()
}
</script>

<template>
  <div class="kv">
    <div v-for="(r, i) in rows" :key="i" class="row">
      <NInput
        :value="r.k"
        size="small"
        class="mono key"
        :disabled="disabled"
        :placeholder="t('form.key')"
        @update:value="(v: string) => set(i, 'k', v)"
      />
      <NInput
        :value="r.v"
        size="small"
        class="mono"
        :disabled="disabled"
        :placeholder="t('form.value')"
        @update:value="(v: string) => set(i, 'v', v)"
      />
      <NButton
        quaternary
        size="tiny"
        :disabled="disabled"
        :title="t('form.remove')"
        @click="(rows.splice(i, 1), emitRows())"
      >
        <template #icon><NIcon :component="CloseOutline" /></template>
      </NButton>
    </div>
    <NButton size="small" dashed :disabled="disabled" @click="rows.push({ k: '', v: '' })">
      <template #icon><NIcon :component="AddOutline" /></template>
      {{ t('form.addPair') }}
    </NButton>
  </div>
</template>

<style scoped>
.kv {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  width: 100%;
}
.row {
  display: flex;
  gap: 0.25rem;
  align-items: center;
}
.key {
  max-width: 40%;
}
</style>
