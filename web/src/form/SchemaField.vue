<script setup lang="ts">
// Renders one node of an x-ops-annotated JSON Schema and recurses into
// objects and arrays. Behaviour comes only from the schema: types,
// enums and x-ops-* annotations; no provider-specific code.
import {
  NButton,
  NCollapse,
  NCollapseItem,
  NDynamicTags,
  NFormItem,
  NIcon,
  NInput,
  NInputNumber,
  NSelect,
  NSwitch,
  NTag,
} from 'naive-ui'
import { AddOutline, CloseOutline } from '@vicons/ionicons5'
import { computed, inject } from 'vue'
import { useI18n } from 'vue-i18n'

import type { JsonSchema } from '@/api/types'

import GroupPicker from '@/components/GroupPicker.vue'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'

import ArgsEditor from './ArgsEditor.vue'
import { formKey } from './context'
import { getAt, pathKey, type Path } from './doc'
import { errorFor } from './errors'
import KvEditor from './KvEditor.vue'
import { ann, props as orderedProps, schemaType, visible } from './schema'

const props = defineProps<{
  schema: JsonSchema
  value: unknown
  path: Path
  name: string
  root?: boolean
  /** Drawn inside the card of its section: no title of its own. */
  card?: boolean
}>()
const ctx = inject(formKey)!
const { t } = useI18n()

const a = computed(() => ann(props.schema))
const type = computed(() => schemaType(props.schema))
const key = computed(() => pathKey(props.path))
const label = computed(() => (typeof props.schema.title === 'string' ? props.schema.title : props.name))
const help = computed(() => (typeof props.schema.description === 'string' ? props.schema.description : ''))
const disabled = computed(
  () => (a.value.immutable && !ctx.creating.value) || (a.value.adminOnly && !ctx.admin.value),
)
const enumValues = computed(() =>
  Array.isArray(props.schema.enum) ? (props.schema.enum as unknown[]) : null,
)
const itemSchema = computed(() => (props.schema.items ?? {}) as JsonSchema)
const isKv = computed(
  () =>
    type.value === 'object' &&
    (a.value.widget === 'kv' || (props.schema.additionalProperties && !props.schema.properties)),
)
const isSection = computed(() => type.value === 'object' && !isKv.value)
const leaf = computed(() => !isSection.value)
const error = computed(() => errorFor(ctx.errors.value, key.value, leaf.value))
const placeholder = computed(() => {
  const hint = ctx.hints.value[key.value]
  if (hint) return hint
  if (a.value.placeholder) return a.value.placeholder
  const d = props.schema.default
  return d === undefined || typeof d === 'object' ? undefined : String(d)
})

if (leaf.value) ctx.claim(props.path)

/** An object schema that renders as a section of fields (not a key/value table). */
function isSectionSchema(s: JsonSchema): boolean {
  return schemaType(s) === 'object' && !(ann(s).widget === 'kv' || (s.additionalProperties && !s.properties))
}
const titleOf = (s: JsonSchema, name: string) => (typeof s.title === 'string' ? s.title : name)

const children = computed(() => orderedProps(props.schema).filter(([, s]) => visible(s, props.value)))
const basic = computed(() => children.value.filter(([, s]) => !ann(s).advanced))
const advanced = computed(() => children.value.filter(([, s]) => ann(s).advanced))

const options = computed(() =>
  (enumValues.value ?? []).map((v) => ({
    label: a.value.enumLabels?.[String(v)] ?? String(v),
    value: v as string,
  })),
)
const unitOptions = computed(() => ctx.units.value.map((n) => ({ label: n, value: n })))
const triOptions = computed(() => [
  { label: t('form.triDefault'), value: 'default' },
  { label: t('form.triOn'), value: 'on' },
  { label: t('form.triOff'), value: 'off' },
])

function set(v: unknown): void {
  ctx.update(props.path, v === '' || v === null ? undefined : v)
}
// Hints for list items ("spec.process.command.1"); gaps stay undefined.
const argHints = computed(() => {
  const out: (string | undefined)[] = []
  const prefix = key.value + '.'
  for (const [k, v] of Object.entries(ctx.hints.value)) {
    const i = k.startsWith(prefix) ? Number(k.slice(prefix.length)) : NaN
    if (Number.isInteger(i) && i >= 0) out[i] = v
  }
  return Array.from({ length: out.length }, (_, i) => out[i])
})
const list = computed(() => (Array.isArray(props.value) ? (props.value as unknown[]) : []))
function stringList(): string[] {
  return list.value.map((x) => String(x))
}
function setTags(v: string[]): void {
  const numeric = schemaType(itemSchema.value) === 'integer' || schemaType(itemSchema.value) === 'number'
  const out = numeric ? v.map(Number).filter((n) => !Number.isNaN(n)) : v
  set(out.length ? out : undefined)
}
function addItem(): void {
  ctx.update([...props.path, list.value.length], schemaType(itemSchema.value) === 'object' ? {} : '')
}
function removeItem(i: number): void {
  ctx.update([...props.path, i], undefined)
}
</script>

<template>
  <!-- sections: objects with properties. The top level ones are cards with an eyebrow head. -->
  <div v-if="isSection" class="section" :class="{ root, card }" :data-field="key">
    <div v-if="!root && (!card || a.optionalSection)" class="section-head">
      <span class="section-title">{{ label }}</span>
      <NTag v-if="a.effect === 'restart'" size="tiny" type="warning" :bordered="false">{{
        t('form.effectRestart')
      }}</NTag>
      <NSwitch
        v-if="a.optionalSection"
        size="small"
        :value="value !== undefined"
        :data-toggle="key"
        @update:value="(on: boolean) => set(on ? {} : undefined)"
      />
    </div>
    <p v-if="help && !root" class="help tone-muted">{{ help }}</p>
    <p v-if="a.notice" class="notice" role="note">{{ t(`form.notice.${a.notice}`) }}</p>
    <template v-if="!a.optionalSection || value !== undefined">
      <template v-for="[child, s] in basic" :key="child">
        <Card v-if="root && isSectionSchema(s)" class="section-card" :data-section-card="child">
          <CardHead :code="child.toUpperCase()" :title="titleOf(s, child)" />
          <div class="card-body">
            <SchemaField
              :schema="s"
              :value="getAt(value, [child])"
              :path="[...path, child]"
              :name="child"
              card
            />
          </div>
        </Card>
        <SchemaField
          v-else
          :schema="s"
          :value="getAt(value, [child])"
          :path="[...path, child]"
          :name="child"
        />
      </template>
      <NCollapse v-if="advanced.length">
        <NCollapseItem :title="t('form.advanced')" :name="key + '-adv'">
          <SchemaField
            v-for="[child, s] in advanced"
            :key="child"
            :schema="s"
            :value="getAt(value, [child])"
            :path="[...path, child]"
            :name="child"
          />
        </NCollapseItem>
      </NCollapse>
    </template>
  </div>

  <!-- arrays of objects: a list of sub-forms -->
  <NFormItem
    v-else-if="type === 'array' && schemaType(itemSchema) === 'object'"
    :label="label"
    :feedback="error"
    :validation-status="error ? 'error' : undefined"
    :data-field="key"
  >
    <div class="items">
      <div v-for="(item, i) in list" :key="i" class="item">
        <div class="item-fields">
          <SchemaField
            v-for="[child, s] in orderedProps(itemSchema).filter(([, cs]) => visible(cs, item))"
            :key="child"
            :schema="s"
            :value="getAt(item, [child])"
            :path="[...path, i, child]"
            :name="child"
          />
        </div>
        <NButton quaternary size="tiny" :title="t('form.remove')" @click="removeItem(i)">
          <template #icon><NIcon :component="CloseOutline" /></template>
        </NButton>
      </div>
      <NButton size="small" dashed @click="addItem">
        <template #icon><NIcon :component="AddOutline" /></template>
        {{ t('form.addItem', { name: label }) }}
      </NButton>
    </div>
  </NFormItem>

  <!-- booleans: switch, label and help on one line, kept together -->
  <NFormItem
    v-else-if="type === 'boolean' && a.widget !== 'tri-state'"
    :show-label="false"
    :feedback="error"
    :validation-status="error ? 'error' : undefined"
    :data-field="key"
  >
    <label class="bool">
      <NSwitch :value="value === true" :disabled="disabled" @update:value="(v: boolean) => set(v)" />
      <span class="bool-text">
        <span class="bool-label">{{ label }}</span>
        <span v-if="help" class="help tone-muted">{{ help }}</span>
      </span>
    </label>
  </NFormItem>

  <!-- every other field -->
  <NFormItem
    v-else
    :label="label"
    :feedback="error"
    :validation-status="error ? 'error' : undefined"
    :data-field="key"
  >
    <div class="control">
      <p v-if="a.notice" class="notice" role="note">{{ t(`form.notice.${a.notice}`) }}</p>
      <KvEditor v-if="isKv" :value="value" :disabled="disabled" @update="set" />
      <ArgsEditor
        v-else-if="type === 'array' && a.widget === 'args'"
        :value="value"
        :hints="argHints"
        :disabled="disabled"
        @update="(v: string[]) => set(v.length ? v : undefined)"
      />
      <NDynamicTags
        v-else-if="type === 'array'"
        :value="stringList()"
        :disabled="disabled"
        @update:value="setTags"
      />
      <NSelect
        v-else-if="a.widget === 'tri-state'"
        :value="value === true ? 'on' : value === false ? 'off' : 'default'"
        :options="triOptions"
        :disabled="disabled"
        @update:value="(v: string) => set(v === 'on' ? true : v === 'off' ? false : undefined)"
      />
      <NInputNumber
        v-else-if="type === 'integer' || type === 'number'"
        :value="typeof value === 'number' ? value : null"
        :placeholder="placeholder"
        :disabled="disabled"
        :precision="type === 'integer' ? 0 : undefined"
        @update:value="(v: number | null) => set(v ?? undefined)"
      />
      <NSelect
        v-else-if="enumValues"
        :value="(value as string) ?? null"
        :options="options"
        clearable
        :disabled="disabled"
        :placeholder="placeholder"
        @update:value="set"
      />
      <NSelect
        v-else-if="a.widget === 'unit-ref'"
        :value="(value as string) ?? null"
        :options="unitOptions"
        filterable
        tag
        :disabled="disabled"
        @update:value="set"
      />
      <GroupPicker
        v-else-if="a.widget === 'group-ref'"
        :value="(value as string) ?? ''"
        :groups="ctx.groups.value"
        :disabled="disabled"
        @update:value="(v: string) => set(v || undefined)"
      />
      <NInput
        v-else
        :value="value === undefined || value === null ? '' : String(value)"
        :placeholder="placeholder"
        :disabled="disabled"
        :class="{ mono: a.widget === 'duration' }"
        @update:value="set"
      />
      <span v-if="help" class="help tone-muted">{{ help }}</span>
    </div>
  </NFormItem>
</template>

<style scoped>
.section {
  border-left: 2px solid var(--line-2);
  padding: 0.25rem 0 0.25rem 0.75rem;
  margin: 0.375rem 0 0.625rem;
}
.section.root {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  border-left: none;
  padding-left: 0;
  margin: 0;
}
.section.card {
  border-left: none;
  padding: 0;
  margin: 0;
}
.card-body {
  padding: 1rem 1.25rem 0.375rem;
}
.section-head {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin-bottom: 0.25rem;
}
.section-title {
  font-weight: 600;
}
.help {
  font-size: var(--fs-xs);
  margin: 2px 0 0.375rem;
  display: block;
}
.notice {
  margin: 0 0 0.5rem;
  padding: 0.5rem 0.75rem;
  border: 1px solid var(--warn-line);
  border-radius: var(--r-md);
  background: var(--warn-soft);
  font-size: var(--fs-sm);
}
@media (max-width: 47.9375em) {
  .card-body {
    padding: 0.875rem 1rem 0.25rem;
  }
}
.control {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  width: 100%;
  gap: 2px;
}
.bool {
  display: flex;
  align-items: flex-start;
  gap: 0.625rem;
  cursor: pointer;
}
.bool-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.bool-label {
  font-size: var(--fs-md);
  line-height: 1.375rem;
}
.bool .help {
  margin: 0;
}
.items {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  width: 100%;
}
.item {
  display: flex;
  align-items: flex-start;
  gap: 0.375rem;
  border: 1px dashed var(--line-2);
  border-radius: var(--r-sm);
  padding: 0.375rem 0.5rem;
}
.item-fields {
  flex: 1;
}
</style>
