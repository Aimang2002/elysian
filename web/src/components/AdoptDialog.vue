<script setup lang="ts">
// Adopting one discovered object: name (defaults to the lower-case object
// name), title, group, start-on-boot (preset from the object's own boot
// setting; adopting never changes the object) and protected. Problems with
// the name come back as field errors and are shown under the field; the
// name is never changed silently.
import { NAlert, NAutoComplete, NButton, NForm, NFormItem, NInput, NModal, NSwitch } from 'naive-ui'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { Discovered, FieldError } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { fieldErrorText } from '@/utils/messages'

const props = defineProps<{ show: boolean; item: Discovered | null }>()
const emit = defineEmits<{ 'update:show': [v: boolean]; adopted: [name: string] }>()
const { t, te } = useI18n()
const units = useUnitsStore()

const form = reactive({ name: '', title: '', group: '', enabled: false, protected: false })
const fieldErrors = ref<Record<string, string>>({})
const error = ref('')
const busy = ref(false)

const groupOptions = computed(() => {
  const q = form.group.trim()
  return units.groups
    .map((g) => g.name)
    .filter((n) => n && n.includes(q))
    .map((n) => ({ label: n, value: n }))
})
const policy = computed(() => props.item?.attributes?.restart_policy ?? '')

watch(
  () => [props.show, props.item] as const,
  ([open, item]) => {
    if (!open || !item) return
    form.name = item.suggested_name
    form.title = ''
    form.group = ''
    form.enabled = item.suggested?.enabled === true
    form.protected = false
    fieldErrors.value = {}
    error.value = ''
  },
  { immediate: true },
)

async function submit(): Promise<void> {
  if (!props.item) return
  busy.value = true
  fieldErrors.value = {}
  error.value = ''
  try {
    await api.adopt(
      { provider: props.item.provider, name: props.item.name },
      {
        name: form.name.trim(),
        title: form.title.trim() || undefined,
        group: form.group.trim() || undefined,
        enabled: form.enabled,
        protected: form.protected,
      },
    )
    emit('adopted', form.name.trim())
    emit('update:show', false)
  } catch (e) {
    if (e instanceof ApiError && e.code === 'validation_failed') {
      const fields = (e.details?.fields as FieldError[] | undefined) ?? []
      for (const f of fields) {
        const key = (f.field ?? '').replace(/^metadata\./, '').replace(/^spec\./, '')
        fieldErrors.value[key] = fieldErrorText(f, t, te)
      }
      if (!fields.length) error.value = errorMessage(e, t, te)
    } else error.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="item ? t('inbox.dialog.title', { name: item.name }) : ''"
    class="adopt-dialog"
    :mask-closable="!busy"
    data-adopt-dialog
    @update:show="(v: boolean) => emit('update:show', v)"
  >
    <NForm label-placement="top" @submit.prevent="submit">
      <NFormItem
        :label="t('inbox.dialog.name')"
        :feedback="fieldErrors.name ?? t('inbox.dialog.nameHint')"
        :validation-status="fieldErrors.name ? 'error' : undefined"
        :data-adopt-name-error="fieldErrors.name ? '' : undefined"
      >
        <NInput v-model:value="form.name" data-adopt-name />
      </NFormItem>
      <NFormItem
        :label="t('inbox.dialog.title2')"
        :feedback="fieldErrors.title"
        :validation-status="fieldErrors.title ? 'error' : undefined"
      >
        <NInput v-model:value="form.title" data-adopt-title />
      </NFormItem>
      <NFormItem
        :label="t('inbox.dialog.group')"
        :feedback="fieldErrors.group"
        :validation-status="fieldErrors.group ? 'error' : undefined"
      >
        <NAutoComplete v-model:value="form.group" :options="groupOptions" data-adopt-group />
      </NFormItem>
      <NFormItem :label="t('inbox.dialog.enabled')" :show-feedback="false">
        <NSwitch v-model:value="form.enabled" data-adopt-enabled />
      </NFormItem>
      <p class="tone-muted note" data-adopt-enabled-note>
        {{ t('inbox.dialog.enabledNote', { policy: policy || '—' }) }}
      </p>
      <NFormItem :label="t('inbox.dialog.protected')" :feedback="t('inbox.dialog.protectedHint')">
        <NSwitch v-model:value="form.protected" data-adopt-protected />
      </NFormItem>
      <NAlert v-if="error" type="error" :show-icon="true" data-adopt-error>{{ error }}</NAlert>
    </NForm>
    <template #footer>
      <div class="footer">
        <NButton :disabled="busy" @click="emit('update:show', false)">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" :loading="busy" data-adopt-submit @click="submit">{{
          t('inbox.dialog.submit')
        }}</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.adopt-dialog {
  width: min(92vw, 480px);
}
.note {
  margin: -8px 0 12px;
  font-size: 13px;
}
.footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
