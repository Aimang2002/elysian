<script setup lang="ts">
// Create, edit and duplicate units. Form and YAML stay in sync; saving
// runs a dry-run preflight first and shows errors, warnings and effects.
import { NButton, NInput, NModal, NRadioButton, NRadioGroup, NSpace, NTag, useMessage } from 'naive-ui'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { FieldError, Job, Template, UnitDoc } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { clone, getAt, setAt } from '@/form/doc'
import { fieldErrorMap } from '@/form/errors'
import { mergeProviderSchema } from '@/form/schema'
import UnitForm from '@/form/UnitForm.vue'
import { docToYaml, lineOf, YamlParseError, yamlToDoc } from '@/form/yamlText'
import { unitRoute } from '@/router'
import { navCrumb } from '@/shell/nav'
import { useFormsStore } from '@/stores/forms'
import { useSessionStore } from '@/stores/session'
import { useMetaStore } from '@/stores/meta'
import { useUnitsStore } from '@/stores/units'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import Eyebrow from '@/ui/Eyebrow.vue'
import PageHead from '@/ui/PageHead.vue'
import { errorMessage } from '@/utils/errors'
import { fieldErrorText } from '@/utils/messages'

const props = defineProps<{ node?: string; provider?: string; name?: string }>()
// x-ops-admin-only fields (the access path) need an admin session.
const isAdmin = computed(() => session.me?.principal.kind === 'user' && session.me.principal.role === 'admin')
const route = useRoute()
const router = useRouter()
const forms = useFormsStore()
const session = useSessionStore()
const meta = useMetaStore()
const units = useUnitsStore()
const message = useMessage()
const { t, te } = useI18n()

const editing = computed(() => !!props.name)
const editId = computed(() => (editing.value ? `${props.node}/${props.provider}/${props.name}` : ''))
const doc = ref<UnitDoc | null>(null)
const mode = ref<'form' | 'yaml'>('form')
const yamlText = ref('')
const yamlError = ref('')
const fieldErrors = ref<FieldError[]>([])
const errors = computed(() => fieldErrorMap(fieldErrors.value, (e) => fieldErrorText(e, t, te)))
const hints = ref<Record<string, string>>({})
// In YAML mode every error is listed with its path and line.
const yamlErrorList = computed(() =>
  fieldErrors.value.map((e) => ({
    field: e.field ?? '',
    text: fieldErrorText(e, t, te),
    line: mode.value === 'yaml' ? lineOf(yamlText.value, e.field ?? '') : undefined,
  })),
)
const busy = ref(false)
const preflight = ref<Job | null>(null)
const submitError = ref('')

const templates = computed(() =>
  forms.providers.flatMap((p) => (p.templates ?? []).map((tpl) => ({ provider: p.kind, tpl }))),
)
// Providers whose objects exist on their own offer "纳管已有容器" (the
// inbox) next to their templates.
const adoptable = computed(() => forms.providers.filter((p) => p.discovers).map((p) => p.kind))
const providerKind = computed(() =>
  doc.value ? (getAt(doc.value, ['spec', 'provider']) as string | undefined) : undefined,
)
const schema = computed(() =>
  forms.unitSchema ? mergeProviderSchema(forms.unitSchema, forms.provider(providerKind.value)?.schema) : null,
)
const unitNames = computed(() => units.list.map((u) => u.unit.metadata.name).filter((n) => n !== props.name))
const groupNames = computed(() => [
  ...new Set(units.list.map((u) => u.unit.metadata.group ?? '').filter(Boolean)),
])

function init(): void {
  fieldErrors.value = []
  hints.value = {}
  if (editing.value) {
    const v = units.units[editId.value]
    doc.value = v ? clone(v.unit as UnitDoc) : null
    return
  }
  const from = typeof route.query.from === 'string' ? route.query.from : ''
  if (from) {
    const v = units.units[from]
    if (v) {
      let d = clone(v.unit as UnitDoc)
      d = setAt(d, ['metadata', 'name'], '')
      d = setAt(
        d,
        ['metadata', 'title'],
        v.unit.metadata.title ? t('edit.copyTitle', { title: v.unit.metadata.title }) : undefined,
      )
      doc.value = d
    }
    return
  }
  doc.value = null
}

function choose(tpl: Template): void {
  doc.value = clone(tpl.unit as UnitDoc)
  hints.value = { ...(tpl.placeholders ?? {}) }
  mode.value = 'form'
}

function switchMode(next: 'form' | 'yaml'): void {
  if (next === mode.value) return
  if (next === 'yaml') {
    if (doc.value) yamlText.value = docToYaml(doc.value)
    yamlError.value = ''
    mode.value = 'yaml'
    return
  }
  try {
    doc.value = yamlToDoc(yamlText.value)
    yamlError.value = ''
    mode.value = 'form'
  } catch (e) {
    yamlError.value =
      e instanceof YamlParseError
        ? t('edit.yamlError', { line: e.line ?? '?', message: e.message })
        : String(e)
  }
}

function currentDoc(): UnitDoc | null {
  if (mode.value === 'yaml') {
    try {
      const d = yamlToDoc(yamlText.value)
      yamlError.value = ''
      return d
    } catch (e) {
      yamlError.value =
        e instanceof YamlParseError
          ? t('edit.yamlError', { line: e.line ?? '?', message: e.message })
          : String(e)
      return null
    }
  }
  return doc.value
}

async function send(d: UnitDoc, dryRun: boolean, restart = false): Promise<Job> {
  return editing.value ? api.updateUnit(editId.value, d, { dryRun, restart }) : api.createUnit(d, { dryRun })
}

async function check(): Promise<void> {
  const d = currentDoc()
  if (!d) return
  busy.value = true
  submitError.value = ''
  try {
    preflight.value = await send(d, true)
    fieldErrors.value = []
  } catch (e) {
    if (e instanceof ApiError && e.code === 'validation_failed') {
      fieldErrors.value = (e.details?.fields as FieldError[] | undefined) ?? []
      submitError.value = t('edit.fixErrors')
    } else if (e instanceof ApiError && e.code === 'already_exists') {
      const name = String(getAt(d, ['metadata', 'name']) ?? '')
      fieldErrors.value = [
        { field: 'metadata.name', code: 'duplicate', params: { value: name }, message: e.message },
      ]
      submitError.value = t('edit.fixErrors')
    } else if (e instanceof ApiError && e.code === 'dependency_cycle') {
      const cycle = (e.details?.cycle as string[] | undefined) ?? []
      fieldErrors.value = []
      submitError.value = cycle.length
        ? t('errors.dependency_cycle_path', { cycle: cycle.join(' → ') })
        : errorMessage(e, t, te)
    } else {
      submitError.value = errorMessage(e, t, te)
    }
  } finally {
    busy.value = false
  }
}

async function save(restart: boolean): Promise<void> {
  const d = currentDoc()
  if (!d) return
  busy.value = true
  try {
    await send(d, false, restart)
    preflight.value = null
    message.success(editing.value ? t('edit.saved') : t('edit.created'))
    const name = String(getAt(d, ['metadata', 'name']) ?? '')
    const node = props.node ?? units.list[0]?.id.split('/')[0] ?? 'local'
    await router.push(unitRoute(`${node}/${providerKind.value ?? ''}/${name}`))
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else submitError.value = errorMessage(e, t, te)
    preflight.value = null
  } finally {
    busy.value = false
  }
}

const effects = computed(() => preflight.value?.preflight?.effects ?? [])
const warnings = computed(() => preflight.value?.preflight?.warnings ?? [])
const needsRestart = computed(() => effects.value.some((e) => e.code === 'restart_required'))

function warnText(code: string, params?: Record<string, string>): string {
  return te(`preflight.warn.${code}`) ? t(`preflight.warn.${code}`, params ?? {}) : code
}
function effectText(code: string, params?: Record<string, string>): string {
  return te(`preflight.effect.${code}`) ? t(`preflight.effect.${code}`, params ?? {}) : code
}

onMounted(async () => {
  await forms.load()
  init()
})
// The same page instance serves new, duplicate and edit routes, so a route
// change starts over; the unit list arriving later only fills an empty page.
watch(
  () => route.fullPath,
  () => {
    yamlError.value = ''
    submitError.value = ''
    mode.value = 'form'
    init()
  },
)
watch(
  () => units.loaded,
  () => {
    if (!doc.value) init()
  },
)
</script>

<template>
  <div class="edit">
    <PageHead
      :crumb="navCrumb(t, 'units', editing ? t('edit.edit') : t('edit.newUnit'))"
      :title="editing ? t('edit.editTitle', { name }) : t('edit.newTitle')"
    />
    <StateView
      :loading="forms.loading || (editing && !units.loaded)"
      :error="forms.error"
      @retry="forms.load(true)"
    >
      <!-- template picker -->
      <div v-if="!editing && !doc" class="templates" data-templates>
        <p class="pick">{{ t('edit.pickTemplate') }}</p>
        <button
          v-for="{ provider: kind, tpl } in templates"
          :key="kind + tpl.id"
          type="button"
          class="tpl"
          :data-template="tpl.id"
          @click="choose(tpl)"
        >
          <Eyebrow small>{{ meta.displayOf(kind).code }}</Eyebrow>
          <span class="tpl-title">{{ tpl.title }}</span>
          <span class="tpl-desc">{{ tpl.description }}</span>
        </button>
        <button
          v-for="kind in adoptable"
          :key="'adopt-' + kind"
          type="button"
          class="tpl"
          :data-adopt-entry="kind"
          @click="router.push({ name: 'inbox', query: { provider: kind } })"
        >
          <Eyebrow small>{{ meta.displayOf(kind).code }}</Eyebrow>
          <span class="tpl-title">{{
            te(`edit.adoptExistingBy.${kind}`) ? t(`edit.adoptExistingBy.${kind}`) : t('edit.adoptExisting')
          }}</span>
          <span class="tpl-desc">{{
            te(`edit.adoptExistingHintBy.${kind}`)
              ? t(`edit.adoptExistingHintBy.${kind}`)
              : t('edit.adoptExistingHint')
          }}</span>
        </button>
      </div>
      <StateView v-else-if="editing && !doc" :empty="true" :empty-text="t('detail.notFound')" />
      <template v-else-if="doc && schema">
        <Card v-if="yamlError" tone="danger" data-yaml-error
          ><p class="problem">{{ yamlError }}</p></Card
        >
        <Card v-if="submitError && !(mode === 'yaml' && yamlErrorList.length)" tone="danger" data-submit-error
          ><p class="problem">{{ submitError }}</p></Card
        >
        <Card v-if="mode === 'yaml' && yamlErrorList.length" tone="danger" data-yaml-errors>
          <div class="problem">
            <div>{{ t('edit.fixErrors') }}</div>
            <ul class="errlist">
              <li v-for="(e, i) in yamlErrorList" :key="i" :data-yaml-error-field="e.field">
                <span v-if="e.line" class="tone-muted">{{ t('edit.yamlErrorLine', { line: e.line }) }}</span>
                <code class="mono">{{ e.field || t('form.document') }}</code>
                <span>{{ e.text }}</span>
              </li>
            </ul>
          </div>
        </Card>
        <UnitForm
          v-if="mode === 'form'"
          v-model:doc="doc"
          :schema="schema"
          :creating="!editing"
          :admin="isAdmin"
          :errors="errors"
          :units="unitNames"
          :groups="groupNames"
          :hints="hints"
        />
        <Card v-else>
          <CardHead code="YAML" :title="t('edit.modeYaml')" />
          <div class="yaml-body">
            <NInput
              v-model:value="yamlText"
              type="textarea"
              class="mono yaml"
              :autosize="{ minRows: 18, maxRows: 40 }"
              :input-props="{ spellcheck: false }"
              data-yaml-editor
            />
          </div>
        </Card>
        <!-- The action bar: pinned to the bottom of the window on desktop, to the top (under the bar) on a phone. -->
        <div class="actionbar" data-toolbar>
          <NRadioGroup :value="mode" size="small" data-mode-switch @update:value="switchMode">
            <NRadioButton value="form" data-mode="form">{{ t('edit.modeForm') }}</NRadioButton>
            <NRadioButton value="yaml" data-mode="yaml">{{ t('edit.modeYaml') }}</NRadioButton>
          </NRadioGroup>
          <NSpace :size="8">
            <NButton @click="router.back()">{{ t('common.cancel') }}</NButton>
            <NButton type="primary" :loading="busy" data-save @click="check">{{ t('edit.save') }}</NButton>
          </NSpace>
        </div>
      </template>
    </StateView>

    <NModal
      :show="preflight !== null"
      preset="card"
      :title="t('edit.preflightTitle')"
      style="max-width: 35rem"
      @close="preflight = null"
    >
      <div data-preflight>
        <h3 class="sub">{{ t('edit.effects') }}</h3>
        <ul class="list">
          <li v-for="e in effects" :key="e.code" :data-effect="e.code">{{ effectText(e.code, e.params) }}</li>
        </ul>
        <template v-if="warnings.length">
          <h3 class="sub">{{ t('edit.warnings') }}</h3>
          <ul class="list">
            <li v-for="(w, i) in warnings" :key="i" class="tone-warn" :data-warning="w.code">
              {{ warnText(w.code, w.params) }}
              <NTag v-if="w.field" size="tiny" :bordered="false" class="mono">{{ w.field }}</NTag>
            </li>
          </ul>
          <p class="tone-muted">{{ t('edit.warningsHint') }}</p>
        </template>
      </div>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="preflight = null">{{ t('common.cancel') }}</NButton>
          <NButton
            :type="needsRestart ? 'default' : 'primary'"
            :loading="busy"
            data-confirm-save
            @click="save(false)"
            >{{ t('edit.save') }}</NButton
          >
          <NButton
            v-if="needsRestart"
            type="primary"
            :loading="busy"
            data-confirm-save-restart
            @click="save(true)"
            >{{ t('edit.saveRestart') }}</NButton
          >
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.edit {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.templates {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(15rem, 1fr));
  gap: var(--card-gap);
}
.pick {
  grid-column: 1 / -1;
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.tpl {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0.375rem;
  padding: 1rem 1.125rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--card);
  color: var(--text);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--ease);
}
.tpl:hover {
  background: var(--hover);
}
.tpl-title {
  font-weight: 600;
}
.tpl-desc {
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.yaml-body {
  padding: 0.875rem 1rem;
}
.yaml {
  font-size: var(--fs-sm);
}
.problem {
  margin: 0;
  padding: 0.75rem 1.25rem;
  font-size: var(--fs-sm);
  color: var(--danger);
}
div.problem {
  color: var(--text);
}
.errlist {
  margin: 0.25rem 0 0;
  padding-left: 1.125rem;
}
.errlist li > * + * {
  margin-left: 0.375rem;
}
/* Mode switch and save stay reachable while the form scrolls: pinned to the
   bottom of the window on desktop, to the top under the bar on a phone. */
.actionbar {
  position: sticky;
  bottom: 1rem;
  z-index: 5;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
  padding: 0.625rem 0.875rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
}
@supports not (backdrop-filter: blur(1px)) {
  .actionbar {
    background: var(--pop);
  }
}
@media (max-width: 47.9375em) {
  .edit > :first-child {
    order: -2;
  }
  .actionbar {
    order: -1;
    top: calc(var(--topbar-h) + 0.5rem);
    bottom: auto;
    padding: 0.5rem 0.625rem;
  }
  .actionbar :deep(.n-button) {
    height: 2.25rem;
  }
}
.sub {
  margin: 0.5rem 0 0.25rem;
  font-size: var(--fs-md);
}
.list {
  margin: 0;
  padding-left: 1.125rem;
}
</style>
