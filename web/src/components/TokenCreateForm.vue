<script setup lang="ts">
// Creating a token, laid out like GitHub's fine-grained tokens (SPEC-0005
// 3.3): name, kind, expiry, a template, one row per permission of the
// vocabulary, and the resource scope. Picking a template fills the rows;
// changing a row (or the scope) makes the token "custom". The secret is
// never kept here: the caller shows it once.
import {
  NButton,
  NCheckbox,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NModal,
  NRadioButton,
  NRadioGroup,
  NSelect,
  NSpace,
  NTag,
  useMessage,
  type SelectOption,
} from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import {
  FORBIDDEN,
  PERMISSIONS,
  TEMPLATE_NAMES,
  isForbidden,
  templatePermissions,
  type TemplateName,
} from '@/api/permissions'
import type { PermissionName, PermissionResources, TokenCreateRequest } from '@/api/types'
import { ApiError } from '@/api/http'
import { useMetaStore } from '@/stores/meta'
import { useSessionStore } from '@/stores/session'
import { useTokensStore } from '@/stores/tokens'
import { useUnitsStore } from '@/stores/units'
import Notice from '@/ui/Notice.vue'
import { errorMessage } from '@/utils/errors'

const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{ 'update:show': [boolean]; created: [secret: string] }>()

const { t, te } = useI18n()
const message = useMessage()
const tokens = useTokensStore()
const session = useSessionStore()
const meta = useMetaStore()
const units = useUnitsStore()

type Scope = 'all' | 'providers' | 'units'
type PermMap = Record<string, boolean>

const name = ref('')
const kind = ref<'token' | 'agent'>('token')
const expiry = ref('720h')
const customDays = ref(30)
const never = ref(false)
const template = ref<TemplateName>('read')
const granted = ref<PermMap>({})
const scope = ref<Scope>('all')
const providers = ref<string[]>([])
const unitIDs = ref<string[]>([])
const busy = ref(false)
const error = ref('')

const isAdmin = computed(() => session.me?.principal.kind === 'user' && session.me.principal.role === 'admin')

const expiryOptions = computed(() => [
  { label: t('settings.expiresOptions.d7'), value: '168h' },
  { label: t('settings.expiresOptions.d30'), value: '720h' },
  { label: t('settings.expiresOptions.d90'), value: '2160h' },
  { label: t('settings.expiresOptions.custom'), value: 'custom' },
])

const templateOptions = computed<SelectOption[]>(() => [
  ...TEMPLATE_NAMES.map((n) => ({ label: t(`settings.templates.${n}`), value: n })),
  { label: t('settings.templates.custom'), value: 'custom' },
])

const providerOptions = computed<SelectOption[]>(() =>
  meta.providers.map((p) => ({ label: p.display?.title ?? p.kind, value: p.kind })),
)

const unitOptions = computed<SelectOption[]>(() =>
  units.list.map((u) => ({
    label: `${u.unit.metadata.title || u.unit.metadata.name} · ${u.id}`,
    value: u.id,
  })),
)

const permissionLabel = (p: PermissionName): string => {
  const key = `permission.names.${p}`
  return te(key) ? t(key) : p
}

const chosen = computed(() => PERMISSIONS.filter((p) => granted.value[p]))

/** The rows still equal a template and the scope is everything: send the template. */
const effectiveTemplate = computed(() => {
  if (scope.value !== 'all') return 'custom'
  const set = new Set(chosen.value)
  for (const n of TEMPLATE_NAMES) {
    const want = new Set(templatePermissions(n))
    if (want.size === set.size && [...want].every((p) => set.has(p))) return n
  }
  return 'custom'
})

/** Picking a template resets the rows to it (ADR-0014: it is the starting point). */
function applyTemplate(n: TemplateName | 'custom'): void {
  if (n === 'custom') return
  const map: PermMap = {}
  for (const p of templatePermissions(n)) map[p] = true
  granted.value = map
}

watch(template, (n) => applyTemplate(n))

watch(
  () => props.show,
  (open) => {
    if (!open) return
    name.value = ''
    kind.value = 'token'
    expiry.value = '720h'
    customDays.value = 30
    never.value = false
    template.value = 'read'
    applyTemplate('read')
    scope.value = 'all'
    providers.value = []
    unitIDs.value = []
    error.value = ''
    void meta.load()
    void units.load()
  },
)

function close(): void {
  emit('update:show', false)
}

function resources(): PermissionResources {
  switch (scope.value) {
    case 'providers':
      return { providers: providers.value }
    case 'units':
      return { units: unitIDs.value }
    default:
      return { all: true }
  }
}

function expiresIn(): string | undefined {
  if (never.value) return undefined
  if (expiry.value === 'custom') return `${Math.round(customDays.value * 24)}h`
  return expiry.value
}

async function submit(): Promise<void> {
  error.value = ''
  if (!name.value.trim()) return void (error.value = t('settings.nameRequired'))
  if (chosen.value.length === 0) return void (error.value = t('settings.permsRequired'))
  if (scope.value === 'providers' && providers.value.length === 0)
    return void (error.value = t('settings.scopeProvidersRequired'))
  if (scope.value === 'units' && unitIDs.value.length === 0)
    return void (error.value = t('settings.scopeUnitsRequired'))
  const ttl = expiresIn()
  if (!never.value && !ttl) return void (error.value = t('settings.expiryRequired'))
  const req: TokenCreateRequest = {
    name: name.value.trim(),
    kind: kind.value,
    ...(never.value ? { never_expires: true, confirm_never_expires: true } : { expires_in: ttl }),
  }
  if (effectiveTemplate.value === 'custom') {
    req.template = 'custom'
    req.statements = [{ permissions: chosen.value, resources: resources(), effect: 'allow' }]
  } else {
    req.template = effectiveTemplate.value
  }
  busy.value = true
  try {
    const secret = await tokens.create(req)
    message.success(t('settings.tokenCreated'))
    emit('created', secret)
    close()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'forbidden') error.value = errorMessage(e, t, te)
    else error.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="t('settings.createToken')"
    :style="{ width: 'min(720px, calc(100vw - 32px))' }"
    :bordered="false"
    @update:show="emit('update:show', $event)"
  >
    <NForm class="token-form" @submit.prevent="submit">
      <NFormItem :label="t('settings.tokenName')">
        <NInput v-model:value="name" maxlength="100" :placeholder="t('settings.tokenNamePlaceholder')" />
      </NFormItem>

      <NFormItem :label="t('settings.tokenKind')">
        <NRadioGroup v-model:value="kind">
          <NRadioButton value="token">{{ t('settings.tokenKinds.token') }}</NRadioButton>
          <NRadioButton value="agent">{{ t('settings.tokenKinds.agent') }}</NRadioButton>
        </NRadioGroup>
      </NFormItem>

      <NFormItem :label="t('settings.expires')">
        <div class="stack">
          <NRadioGroup v-model:value="expiry" :disabled="never">
            <NRadioButton v-for="o in expiryOptions" :key="o.value" :value="o.value">
              {{ o.label }}
            </NRadioButton>
          </NRadioGroup>
          <div v-if="expiry === 'custom' && !never" class="inline">
            <NInputNumber v-model:value="customDays" :min="1" :max="365" :step="1" class="days" />
            <span class="hint">{{ t('settings.days') }}</span>
          </div>
          <NCheckbox v-if="isAdmin" v-model:checked="never">
            {{ t('settings.expiresOptions.never') }}
          </NCheckbox>
          <Notice v-if="never" tone="warn">{{ t('settings.neverWarn') }}</Notice>
          <p v-else class="hint">{{ t('settings.expiryHint') }}</p>
        </div>
      </NFormItem>

      <NFormItem :label="t('settings.template')">
        <div class="stack">
          <NSelect
            :value="template"
            :options="templateOptions"
            class="template-select"
            @update:value="(v: string) => (template = v as TemplateName)"
          />
          <p class="hint">{{ t('settings.templateHint') }}</p>
        </div>
      </NFormItem>

      <div class="section">
        <div class="section-head">
          <span class="label">{{ t('settings.permissions') }}</span>
          <span class="hint">{{ t('settings.permissionCount', { count: chosen.length }) }}</span>
        </div>
        <ul class="perms">
          <li v-for="p in PERMISSIONS" :key="p" class="perm" :data-permission="p">
            <span class="perm-name">
              {{ permissionLabel(p) }}
              <span class="mono perm-code">{{ p }}</span>
              <NTag v-if="isForbidden(p)" size="tiny" :bordered="false">{{
                t('settings.permissionForbidden')
              }}</NTag>
            </span>
            <NSelect
              :value="granted[p] ? 'allow' : 'none'"
              :disabled="FORBIDDEN.includes(p)"
              :options="[
                { label: t('settings.permissionNone'), value: 'none' },
                { label: t('settings.permissionAllow'), value: 'allow' },
              ]"
              size="small"
              class="perm-select"
              @update:value="(v: string) => (granted[p] = v === 'allow')"
            />
          </li>
        </ul>
      </div>

      <div class="section">
        <span class="label">{{ t('settings.scope') }}</span>
        <NRadioGroup v-model:value="scope" class="scope">
          <NRadioButton value="all">{{ t('settings.scopeAll') }}</NRadioButton>
          <NRadioButton value="providers">{{ t('settings.scopeProviders') }}</NRadioButton>
          <NRadioButton value="units">{{ t('settings.scopeUnits') }}</NRadioButton>
        </NRadioGroup>
        <div v-if="scope === 'providers'" class="stack">
          <NSelect
            v-model:value="providers"
            multiple
            filterable
            :options="providerOptions"
            :placeholder="t('settings.scopeProvidersPlaceholder')"
          />
        </div>
        <div v-if="scope === 'units'" class="stack">
          <NSelect
            v-model:value="unitIDs"
            multiple
            filterable
            :options="unitOptions"
            :placeholder="t('settings.scopeUnitsPlaceholder')"
          />
        </div>
        <p class="hint">{{ t('settings.scopeHint') }}</p>
      </div>

      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </NForm>
    <template #footer>
      <NSpace justify="end">
        <NButton @click="close">{{ t('common.cancel') }}</NButton>
        <NButton type="primary" :loading="busy" @click="submit">{{ t('settings.createToken') }}</NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.token-form {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.stack {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.inline {
  display: flex;
  align-items: center;
  gap: 8px;
}
.days {
  width: 120px;
}
.template-select {
  max-width: 280px;
}
.section {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 14px 0 4px;
  border-top: 1px solid var(--line);
}
.section-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}
.label {
  font-size: var(--fs-sm);
  font-weight: 600;
}
.hint {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.perms {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.perm {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 40px;
  padding: 4px 0;
  border-bottom: 1px solid var(--line);
}
.perm-name {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--fs-sm);
  min-width: 0;
}
.perm-code {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.perm-select {
  width: 108px;
  flex: none;
}
.scope {
  flex-wrap: wrap;
}
.error {
  margin: 8px 0 0;
  font-size: var(--fs-sm);
  color: var(--danger);
}
@media (max-width: 560px) {
  .perm {
    align-items: flex-start;
    flex-direction: column;
    gap: 6px;
    padding: 8px 0;
  }
  .perm-select {
    width: 100%;
  }
  .template-select {
    max-width: none;
  }
}
</style>
