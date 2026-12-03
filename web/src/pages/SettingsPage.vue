<script setup lang="ts">
import {
  NButton,
  NDataTable,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSpace,
  NTag,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import { computed, h, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { api } from '@/api/client'
import type { Statement, Token } from '@/api/types'
import AgentSettings from '@/components/AgentSettings.vue'
import AlertRuleSettings from '@/components/AlertRuleSettings.vue'
import GroupSettings from '@/components/GroupSettings.vue'
import NotifySettings from '@/components/NotifySettings.vue'
import RunbookSettings from '@/components/RunbookSettings.vue'
import StateView from '@/components/StateView.vue'
import TokenCreateForm from '@/components/TokenCreateForm.vue'
import { navCrumb } from '@/shell/nav'
import { useSessionStore } from '@/stores/session'
import { useTokensStore } from '@/stores/tokens'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import ConfirmPop from '@/ui/ConfirmPop.vue'
import PageHead from '@/ui/PageHead.vue'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'
import { remPx } from '@/utils/rem'

const tokens = useTokensStore()
const session = useSessionStore()
const message = useMessage()
const { t, te } = useI18n()

const isUser = computed(() => session.me?.principal.kind === 'user')

// --- tokens -----------------------------------------------------------------
const showCreate = ref(false)
const secret = ref<string | null>(null)

function openCreate(): void {
  showCreate.value = true
}

function created(s: string): void {
  secret.value = s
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

/** The template of a token, localised; "custom" when the rows were adjusted. */
function templateLabel(tok: Token): string {
  const name = tok.template
  if (name && name !== 'custom' && te(`settings.templates.${name}`)) return t(`settings.templates.${name}`)
  return t('settings.templates.custom')
}

/** The resource scope of a token's statements, in one line. */
function scopeSummary(tok: Token): string {
  const stmts = tok.statements ?? []
  if (stmts.some((s: Statement) => s.resources?.all)) return t('settings.scopeSummary.all')
  const providers = new Set<string>()
  const units = new Set<string>()
  for (const s of stmts) {
    for (const p of s.resources?.providers ?? []) providers.add(p)
    for (const u of s.resources?.units ?? []) units.add(u)
  }
  const parts: string[] = []
  if (providers.size) parts.push(t('settings.scopeSummary.providers', { list: [...providers].join(', ') }))
  if (units.size) parts.push(t('settings.scopeSummary.units', { count: units.size }))
  return parts.length ? parts.join(' · ') : t('settings.scopeSummary.none')
}

const columns = computed<DataTableColumns<Token>>(() => [
  {
    title: t('settings.tokenName'),
    key: 'name',
    minWidth: remPx(11.25),
    render: (tok) => [
      tok.name,
      ...(tok.kind === 'agent'
        ? [
            h(NTag, { size: 'tiny', type: 'info', bordered: false, style: 'margin-left:0.375rem' }, () =>
              t('settings.tokenKinds.agent'),
            ),
          ]
        : []),
      ...(tok.revoked_at
        ? [
            h(NTag, { size: 'tiny', type: 'error', bordered: false, style: 'margin-left:0.375rem' }, () =>
              t('settings.revoked'),
            ),
          ]
        : []),
    ],
  },
  {
    title: t('settings.template'),
    key: 'template',
    width: remPx(6.875),
    render: (tok) => templateLabel(tok),
  },
  {
    title: t('settings.scope'),
    key: 'scope',
    minWidth: remPx(10),
    render: (tok) => scopeSummary(tok),
  },
  {
    title: t('settings.expiresAt'),
    key: 'expires_at',
    width: remPx(11.25),
    render: (tok) => {
      if (tok.expires_at) return formatTime(tok.expires_at)
      return h(NTag, { size: 'tiny', type: 'warning', bordered: false }, () => t('settings.expirySuggested'))
    },
  },
  {
    title: t('settings.lastUsed'),
    key: 'last_used_at',
    minWidth: remPx(11.875),
    render: (tok) => {
      if (!tok.last_used_at) return t('time.never')
      const at = formatTime(tok.last_used_at)
      return tok.last_used_ip ? `${at} · ${tok.last_used_ip}` : at
    },
  },
  {
    title: t('settings.format'),
    key: 'format',
    width: remPx(6.25),
    render: (tok) => t(`settings.formats.${tok.format}`),
  },
  {
    title: '',
    key: 'actions',
    width: remPx(5.625),
    align: 'right',
    render: (tok) =>
      tok.revoked_at
        ? null
        : h(
            ConfirmPop,
            { text: t('settings.revokeConfirm', { name: tok.name }), onConfirm: () => void revoke(tok) },
            {
              trigger: () =>
                h(NButton, { size: 'small', type: 'error', secondary: true }, () => t('settings.revoke')),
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

    <Card aria-labelledby="rules-title" data-settings-rules>
      <CardHead code="RULES" :title="t('notify.rulesTitle')" title-id="rules-title" />
      <p class="hint pad">{{ t('notify.rulesHint') }}</p>
      <AlertRuleSettings />
    </Card>

    <Card id="runbooks" aria-labelledby="runbooks-title" data-settings-runbooks>
      <CardHead code="RUNBOOKS" :title="t('runbooks.title')" title-id="runbooks-title" />
      <RunbookSettings />
    </Card>

    <Card id="notify" aria-labelledby="notify-title" data-settings-notify>
      <CardHead code="NOTIFY" :title="t('notify.channelsTitle')" title-id="notify-title" />
      <NotifySettings />
    </Card>

    <Card id="agents" aria-labelledby="agents-title" data-settings-agents>
      <CardHead code="AGENTS" :title="t('agents.title')" title-id="agents-title" />
      <AgentSettings />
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
            :scroll-x="remPx(67.5)"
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

    <TokenCreateForm v-model:show="showCreate" @created="created" />

    <NModal
      :show="secret !== null"
      preset="card"
      :title="t('settings.secretTitle')"
      :style="{ width: 'min(32.5rem, calc(100vw - 2rem))' }"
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
  padding: 0.875rem 1.25rem 1.125rem;
}
.hint {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.table {
  padding: 0 0.5rem 0.5rem;
}
.table :deep(.n-data-table-th) {
  height: 2.5rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.pw-form {
  max-width: 22.5rem;
}
.error {
  margin: 0 0 0.75rem;
  font-size: var(--fs-sm);
  color: var(--danger);
}
.warn-note {
  margin: 0 0 0.75rem;
  padding: 0.625rem 0.75rem;
  border: 1px solid var(--warn-line);
  border-radius: var(--r-md);
  background: var(--warn-soft);
  font-size: var(--fs-sm);
}
@media (max-width: 47.9375em) {
  .pad {
    padding: 0.75rem 1rem 1rem;
  }
}
</style>
