<script setup lang="ts">
import {
  NButton,
  NCheckboxGroup,
  NCheckbox,
  NDataTable,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NPopconfirm,
  NRadioButton,
  NRadioGroup,
  NSelect,
  NSpace,
  NTag,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import { computed, h, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { api } from '@/api/client'
import type { Token, TokenCreateRequest } from '@/api/types'
import GroupSettings from '@/components/GroupSettings.vue'
import StateView from '@/components/StateView.vue'
import { navCrumb } from '@/shell/nav'
import { useSessionStore } from '@/stores/session'
import { useTokensStore } from '@/stores/tokens'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import PageHead from '@/ui/PageHead.vue'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'

type Scope = NonNullable<TokenCreateRequest['scopes']>[number]

const tokens = useTokensStore()
const session = useSessionStore()
const message = useMessage()
const { t, te } = useI18n()

const isUser = computed(() => session.me?.principal.kind === 'user')

// --- tokens -----------------------------------------------------------------
const showCreate = ref(false)
const form = ref<{ name: string; kind: 'token' | 'agent'; scopes: Scope[]; expires: string }>({
  name: '',
  kind: 'token',
  scopes: ['read'],
  expires: '',
})
const formError = ref('')
const creating = ref(false)
const secret = ref<string | null>(null)

const expiresOptions = computed(() => [
  { label: t('settings.expiresOptions.never'), value: '' },
  { label: t('settings.expiresOptions.d7'), value: '168h' },
  { label: t('settings.expiresOptions.d30'), value: '720h' },
  { label: t('settings.expiresOptions.d90'), value: '2160h' },
])

function openCreate(): void {
  form.value = { name: '', kind: 'token', scopes: ['read'], expires: '' }
  formError.value = ''
  showCreate.value = true
}

async function create(): Promise<void> {
  if (!form.value.name.trim()) return void (formError.value = t('settings.nameRequired'))
  if (form.value.scopes.length === 0) return void (formError.value = t('settings.scopeRequired'))
  creating.value = true
  try {
    secret.value = await tokens.create({
      name: form.value.name.trim(),
      kind: form.value.kind,
      scopes: form.value.scopes,
      expires_in: form.value.expires || undefined,
    })
    showCreate.value = false
  } catch (e) {
    formError.value = errorMessage(e, t, te)
  } finally {
    creating.value = false
  }
}

async function copySecret(): Promise<void> {
  if (!secret.value) return
  try {
    await navigator.clipboard.writeText(secret.value)
    message.success(t('common.copied'))
  } catch {
    // clipboard unavailable (non-secure context): the user copies manually
  }
}

async function revoke(tok: Token): Promise<void> {
  try {
    await tokens.revoke(tok.id)
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}

const columns = computed<DataTableColumns<Token>>(() => [
  {
    title: t('settings.tokenName'),
    key: 'name',
    render: (tok) => [
      tok.name,
      tok.revoked_at
        ? h(NTag, { size: 'tiny', type: 'error', bordered: false, style: 'margin-left:6px' }, () =>
            t('settings.revoked'),
          )
        : null,
    ],
  },
  {
    title: t('settings.tokenKind'),
    key: 'kind',
    width: 100,
    render: (tok) => t(`settings.tokenKinds.${tok.kind}`),
  },
  {
    title: t('settings.scopes'),
    key: 'scopes',
    render: (tok) => tok.scopes.map((s) => t(`settings.scopeNames.${s}`)).join(', '),
  },
  {
    title: t('settings.createdAt'),
    key: 'created_at',
    width: 170,
    render: (tok) => formatTime(tok.created_at),
  },
  {
    title: t('settings.lastUsed'),
    key: 'last_used_at',
    width: 170,
    render: (tok) => formatTime(tok.last_used_at) || t('time.never'),
  },
  {
    title: t('settings.expiresAt'),
    key: 'expires_at',
    width: 170,
    render: (tok) => formatTime(tok.expires_at) || t('settings.expiresOptions.never'),
  },
  {
    title: '',
    key: 'actions',
    width: 90,
    render: (tok) =>
      tok.revoked_at
        ? null
        : h(
            NPopconfirm,
            { onPositiveClick: () => void revoke(tok) },
            {
              trigger: () =>
                h(NButton, { size: 'small', type: 'error', secondary: true }, () => t('settings.revoke')),
              default: () => t('settings.revokeConfirm', { name: tok.name }),
            },
          ),
  },
])

// --- password -----------------------------------------------------------------
const pw = ref({ current: '', next: '', repeat: '' })
const pwError = ref('')
const pwBusy = ref(false)

async function changePassword(): Promise<void> {
  pwError.value = ''
  if (pw.value.next.length < 8) return void (pwError.value = t('settings.passwordTooShort'))
  if (pw.value.next !== pw.value.repeat) return void (pwError.value = t('settings.passwordMismatch'))
  pwBusy.value = true
  try {
    await api.changePassword(pw.value.current, pw.value.next)
    pw.value = { current: '', next: '', repeat: '' }
    message.success(t('settings.passwordChanged'))
  } catch (e) {
    pwError.value = errorMessage(e, t, te)
  } finally {
    pwBusy.value = false
  }
}

onMounted(() => void tokens.load())
</script>

<template>
  <div class="settings">
    <PageHead :crumb="navCrumb(t, 'settings')" :title="t('nav.settings')" />

    <Card aria-labelledby="groups-title" data-settings-groups>
      <CardHead code="GROUPS" :title="t('groups.title')" title-id="groups-title" />
      <div class="pad"><GroupSettings /></div>
    </Card>

    <Card aria-labelledby="tokens-title" data-settings-tokens>
      <CardHead code="TOKENS" :title="t('settings.tokens')" title-id="tokens-title">
        <NButton type="primary" @click="openCreate">{{ t('settings.createToken') }}</NButton>
      </CardHead>
      <p class="hint pad">{{ t('settings.tokensHint') }}</p>
      <StateView
        :loading="!tokens.loaded && tokens.loading"
        :error="tokens.error"
        :empty="tokens.loaded && tokens.items.length === 0"
        :empty-text="t('settings.tokensEmpty')"
        @retry="tokens.load()"
      >
        <div class="table">
          <NDataTable
            :columns="columns"
            :data="tokens.items"
            :row-key="(tok: Token) => tok.id"
            size="small"
            :bordered="false"
            :scroll-x="900"
          />
        </div>
      </StateView>
    </Card>

    <Card aria-labelledby="password-title" data-settings-password>
      <CardHead code="ACCOUNT" :title="t('settings.password')" title-id="password-title" />
      <div class="pad">
        <p v-if="!isUser" class="tone-muted">{{ t('settings.passwordUserOnly') }}</p>
        <NForm v-else class="pw-form" @submit.prevent="changePassword">
          <NFormItem :label="t('settings.currentPassword')">
            <NInput
              v-model:value="pw.current"
              type="password"
              :input-props="{ autocomplete: 'current-password' }"
            />
          </NFormItem>
          <NFormItem :label="t('settings.newPassword')">
            <NInput v-model:value="pw.next" type="password" :input-props="{ autocomplete: 'new-password' }" />
          </NFormItem>
          <NFormItem :label="t('settings.repeatPassword')">
            <NInput
              v-model:value="pw.repeat"
              type="password"
              :input-props="{ autocomplete: 'new-password' }"
            />
          </NFormItem>
          <p v-if="pwError" class="error" role="alert">{{ pwError }}</p>
          <NButton type="primary" :loading="pwBusy" attr-type="submit" @click="changePassword">{{
            t('common.save')
          }}</NButton>
        </NForm>
      </div>
    </Card>

    <NModal
      v-model:show="showCreate"
      preset="card"
      :title="t('settings.createToken')"
      style="max-width: 460px"
    >
      <NForm @submit.prevent="create">
        <NFormItem :label="t('settings.tokenName')">
          <NInput v-model:value="form.name" maxlength="100" />
        </NFormItem>
        <NFormItem :label="t('settings.tokenKind')">
          <NRadioGroup v-model:value="form.kind">
            <NRadioButton value="token">{{ t('settings.tokenKinds.token') }}</NRadioButton>
            <NRadioButton value="agent">{{ t('settings.tokenKinds.agent') }}</NRadioButton>
          </NRadioGroup>
        </NFormItem>
        <NFormItem :label="t('settings.scopes')">
          <NCheckboxGroup v-model:value="form.scopes">
            <NSpace>
              <NCheckbox value="read">{{ t('settings.scopeNames.read') }}</NCheckbox>
              <NCheckbox value="operate">{{ t('settings.scopeNames.operate') }}</NCheckbox>
              <NCheckbox value="admin">{{ t('settings.scopeNames.admin') }}</NCheckbox>
            </NSpace>
          </NCheckboxGroup>
        </NFormItem>
        <NFormItem :label="t('settings.expires')">
          <NSelect v-model:value="form.expires" :options="expiresOptions" />
        </NFormItem>
        <p v-if="formError" class="error" role="alert">{{ formError }}</p>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showCreate = false">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="creating" @click="create">{{
            t('settings.createToken')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal
      :show="secret !== null"
      preset="card"
      :title="t('settings.secretTitle')"
      style="max-width: 520px"
      @close="secret = null"
    >
      <p class="warn-note">{{ t('settings.secretHint') }}</p>
      <NInput :value="secret ?? ''" readonly class="mono" />
      <template #footer>
        <NSpace justify="end">
          <NButton @click="copySecret">{{ t('common.copy') }}</NButton>
          <NButton type="primary" @click="secret = null">{{ t('common.close') }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.settings {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.pad {
  padding: 14px 20px 18px;
}
.hint {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.table {
  padding: 0 8px 8px;
}
.table :deep(.n-data-table-th) {
  height: 40px;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.pw-form {
  max-width: 360px;
}
.error {
  margin: 0 0 12px;
  font-size: var(--fs-sm);
  color: var(--danger);
}
.warn-note {
  margin: 0 0 12px;
  padding: 10px 12px;
  border: 1px solid var(--warn-line);
  border-radius: var(--r-md);
  background: var(--warn-soft);
  font-size: var(--fs-sm);
}
@media (max-width: 767px) {
  .pad {
    padding: 12px 16px 16px;
  }
}
</style>
