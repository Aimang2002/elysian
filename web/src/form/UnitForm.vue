<script setup lang="ts">
// The schema-driven unit form: the generic unit schema with the selected
// provider's schema merged into `spec`. Errors from the preflight show
// under their fields; errors no field claims are listed on top.
import { NForm } from 'naive-ui'
import { computed, provide, ref, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { JsonSchema, UnitDoc } from '@/api/types'
import Card from '@/ui/Card.vue'

import { formKey } from './context'
import { pathKey, setAt, type Path } from './doc'
import { unclaimed } from './errors'
import SchemaField from './SchemaField.vue'

const props = defineProps<{
  schema: JsonSchema
  doc: UnitDoc
  creating: boolean
  /** The session's user is an admin; x-ops-admin-only fields need it. */
  admin?: boolean
  errors: Record<string, string>
  units: string[]
  groups: string[]
  hints?: Record<string, string>
}>()
const emit = defineEmits<{ 'update:doc': [doc: UnitDoc] }>()
const { t } = useI18n()

const claimed = ref(new Set<string>())
// Several edits can arrive before the parent re-renders with the new
// document; chain them on the latest value instead of a stale prop.
let latest = props.doc
watch(
  () => props.doc,
  (d) => (latest = d),
)
provide(formKey, {
  creating: toRef(props, 'creating'),
  admin: computed(() => props.admin === true),
  errors: toRef(props, 'errors'),
  units: toRef(props, 'units'),
  groups: toRef(props, 'groups'),
  hints: computed(() => props.hints ?? {}),
  claim: (p: Path) => claimed.value.add(pathKey(p)),
  update: (p: Path, v: unknown) => {
    latest = setAt(latest, p, v)
    emit('update:doc', latest)
  },
})
const leftovers = computed(() => unclaimed(props.errors, claimed.value))
</script>

<template>
  <NForm label-placement="top" :show-require-mark="false" class="unit-form">
    <Card v-if="leftovers.length" tone="danger" class="leftovers" data-form-errors>
      <div class="leftovers-body">
        <div>{{ t('form.otherErrors') }}</div>
        <ul class="mono">
          <li v-for="[field, msg] in leftovers" :key="field">{{ field || t('form.document') }}: {{ msg }}</li>
        </ul>
      </div>
    </Card>
    <SchemaField :schema="schema" :value="doc" :path="[]" name="" root />
  </NForm>
</template>

<style scoped>
.leftovers {
  margin-bottom: var(--card-gap);
}
.leftovers-body {
  padding: 0.75rem 1.25rem;
  font-size: var(--fs-sm);
}
.leftovers ul {
  margin: 0.25rem 0 0;
  padding-left: 1.125rem;
  font-size: var(--fs-xs);
}
</style>
