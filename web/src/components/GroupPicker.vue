<script setup lang="ts">
// The group picker of the unit form and the adopt dialog: lists the
// existing groups; typing a name that does not exist offers it as a new
// group and says so, so a typo cannot silently create a group.
import { NSelect } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ value: string; groups: string[]; disabled?: boolean }>()
const emit = defineEmits<{ 'update:value': [v: string] }>()
const { t } = useI18n()

const known = computed(() => [...new Set(props.groups.filter(Boolean))].sort())
const isNew = computed(() => !!props.value && !known.value.includes(props.value))
const options = computed(() => [
  ...known.value.map((g) => ({ label: g, value: g })),
  ...(isNew.value ? [{ label: t('groups.newOption', { name: props.value }), value: props.value }] : []),
])
</script>

<template>
  <div class="group-picker" data-group-picker>
    <NSelect
      :value="value || null"
      :options="options"
      filterable
      tag
      clearable
      :disabled="disabled"
      :placeholder="t('groups.pick')"
      :on-create="
        (name: string) => ({ label: t('groups.newOption', { name: name.trim() }), value: name.trim() })
      "
      @update:value="(v: string | null) => emit('update:value', v ?? '')"
    />
    <div v-if="isNew" class="tone-warn hint" data-group-new>
      {{ t('groups.willCreate', { name: value }) }}
    </div>
  </div>
</template>

<style scoped>
.group-picker {
  width: 100%;
}
.hint {
  font-size: var(--fs-xs);
  margin-top: 0.25rem;
}
</style>
