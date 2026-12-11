<script setup lang="ts">
// Settings › AI 代理 (SPEC-0007 3.3): the agents with their template,
// credential expiry, last session and this hour's budget; creating one
// shows its long-lived credential once, with the `elysian mcp` configuration
// to copy; rotating or revoking the credential, deleting the agent.
import { NButton, NInput, NModal, NRadioButton, NRadioGroup, NSelect, useMessage } from 'naive-ui'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { api } from '@/api/client'
import type { Agent, AgentCreated } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useAgentsStore } from '@/stores/agents'
import { useSessionStore } from '@/stores/session'
import ConfirmPop from '@/ui/ConfirmPop.vue'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'

const store = useAgentsStore()
const session = useSessionStore()
const message = useMessage()
const { t, te } = useI18n()
const isUser = computed(() => session.me?.principal.kind === 'user')

function templateLabel(a: Agent): string {
  return te(`agents.templates.${a.template}`)
    ? t(`agents.templates.${a.template}`)
    : t('agents.templates.custom')
}

// --- create ---------------------------------------------------------------------
const showCreate = ref(false)
const form = ref({ name: '', description: '', template: 'ai_ops', expires: '2160h' })
const formError = ref('')
const busy = ref(false)
const expiryOptions = computed(() => [
  { label: t('agents.expiry.d30'), value: '720h' },
  { label: t('agents.expiry.d90'), value: '2160h' },
  { label: t('agents.expiry.d365'), value: '8760h' },
])

function openCreate(): void {
  form.value = { name: '', description: '', template: 'ai_ops', expires: '2160h' }
  formError.value = ''
  showCreate.value = true
}

async function create(): Promise<void> {
  formError.value = ''
  if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(form.value.name)) return void (formError.value = t('agents.nameRule'))
  busy.value = true
  try {
    const a = await store.create({
      name: form.value.name,
      description: form.value.description || undefined,
      template: form.value.template as 'ai_ops' | 'ai_observer',
      expires_in: form.value.expires,
    })
    showCreate.value = false
    shown.value = a
  } catch (e) {
    formError.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}

// --- the credential, shown once ---------------------------------------------------
const shown = ref<AgentCreated | null>(null)
// The panel's public address (notify public_url) when set: the browser may
// have come through a tunnel whose origin must not end up in the snippet.
const publicURL = ref('')
const panelURL = computed(() => (publicURL.value || window.location.origin).replace(/\/+$/, ''))
const credFile = '~/.config/elysian/agent'
// Claude desktop does not expand "~" in args: an absolute path to fill in.
const desktopCredFile = '/Users/<you>/.config/elysian/agent'
const snippets = computed(() => {
  const a = shown.value
  if (!a) return { remote: '', desktop: '', local: '' }
  const args = ['mcp', '--url', panelURL.value, '--credential-file']
  return {
    remote: `elysian ${[...args, credFile].join(' ')}`,
    desktop: JSON.stringify(
      { mcpServers: { elysian: { command: '/usr/local/bin/elysian', args: [...args, desktopCredFile] } } },
      null,
      2,
    ),
    local: `elysian mcp --agent ${a.name}`,
  }
})

async function loadPublicURL(): Promise<void> {
  try {
    publicURL.value = (await api.getChannels()).public_url ?? ''
  } catch {
    publicURL.value = ''
  }
}

async function copy(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    message.success(t('common.copied'))
  } catch {
    // no clipboard (non-secure context): the text stays selectable
  }
}

// --- actions ------------------------------------------------------------------------
async function rotate(a: Agent): Promise<void> {
  try {
    shown.value = await store.rotate(a.name)
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
async function revoke(a: Agent): Promise<void> {
  try {
    await store.revoke(a.name)
    message.success(t('agents.revoked'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
async function remove(a: Agent): Promise<void> {
  try {
    await store.remove(a.name)
    message.success(t('agents.deleted'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}

onMounted(() => {
  if (isUser.value) {
    void store.load()
    void loadPublicURL()
  }
})
</script>

<template>
  <div class="agents" data-agent-settings>
    <div class="head">
      <p class="hint">{{ t('agents.hint') }}</p>
      <NButton v-if="isUser" type="primary" data-agent-create @click="openCreate">{{
        t('agents.create')
      }}</NButton>
    </div>
    <p v-if="!isUser" class="hint">{{ t('agents.userOnly') }}</p>
    <StateView
      v-else
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && store.items.length === 0"
      :empty-text="t('agents.empty')"
      @retry="store.load()"
    >
      <div v-for="a in store.items" :key="a.id" class="row" :data-agent="a.name">
        <div class="main">
          <span class="name mono">{{ a.name }}</span>
          <span class="tag">{{ templateLabel(a) }}</span>
          <span v-if="a.description" class="desc">{{ a.description }}</span>
        </div>
        <dl class="facts">
          <div>
            <dt>{{ t('agents.credential') }}</dt>
            <dd :class="{ 'tone-warn': !a.credential }">
              {{
                a.credential
                  ? t('agents.expiresOn', { time: formatTime(a.credential.expires_at) })
                  : t('agents.noCredential')
              }}
            </dd>
          </div>
          <div>
            <dt>{{ t('agents.lastSession') }}</dt>
            <dd>{{ a.last_session_at ? formatTime(a.last_session_at) : t('time.never') }}</dd>
          </div>
          <div>
            <dt>{{ t('agents.budget') }}</dt>
            <dd class="mono" data-agent-budget>{{ t('agents.used', { n: a.used_this_hour }) }}</dd>
          </div>
        </dl>
        <div class="actions">
          <NButton size="small" data-agent-rotate @click="rotate(a)">{{ t('agents.rotate') }}</NButton>
          <ConfirmPop
            v-if="a.credential"
            :text="t('agents.revokeConfirm', { name: a.name })"
            @confirm="revoke(a)"
          >
            <template #trigger>
              <NButton size="small" type="error" ghost data-agent-revoke>{{ t('agents.revoke') }}</NButton>
            </template>
          </ConfirmPop>
          <ConfirmPop :text="t('agents.deleteConfirm', { name: a.name })" @confirm="remove(a)">
            <template #trigger>
              <NButton size="small" type="error" ghost data-agent-delete>{{ t('agents.delete') }}</NButton>
            </template>
          </ConfirmPop>
        </div>
      </div>
    </StateView>

    <NModal
      v-model:show="showCreate"
      preset="card"
      :title="t('agents.create')"
      :style="{ width: 'min(32.5rem, calc(100vw - 2rem))' }"
    >
      <div class="form" data-agent-form>
        <label class="field">
          <span>{{ t('agents.name') }}</span>
          <NInput v-model:value="form.name" :placeholder="t('agents.namePlaceholder')" data-agent-name />
        </label>
        <label class="field">
          <span>{{ t('agents.description') }}</span>
          <NInput v-model:value="form.description" :maxlength="500" />
        </label>
        <div class="field">
          <span>{{ t('agents.template') }}</span>
          <NRadioGroup v-model:value="form.template" size="small">
            <NRadioButton value="ai_ops" data-template="ai_ops">{{
              t('agents.templates.ai_ops')
            }}</NRadioButton>
            <NRadioButton value="ai_observer" data-template="ai_observer">{{
              t('agents.templates.ai_observer')
            }}</NRadioButton>
          </NRadioGroup>
          <p class="hint">{{ t(`agents.templateHint.${form.template}`) }}</p>
        </div>
        <label class="field">
          <span>{{ t('agents.credentialExpiry') }}</span>
          <NSelect v-model:value="form.expires" :options="expiryOptions" />
        </label>
        <p v-if="formError" class="error" role="alert">{{ formError }}</p>
        <div class="buttons">
          <NButton @click="showCreate = false">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="busy" data-agent-submit @click="create">{{
            t('agents.create')
          }}</NButton>
        </div>
      </div>
    </NModal>

    <NModal
      :show="shown !== null"
      preset="card"
      :title="t('agents.secretTitle', { name: shown?.name ?? '' })"
      :style="{ width: 'min(38.75rem, calc(100vw - 2rem))' }"
      @close="shown = null"
    >
      <div v-if="shown" class="secret" data-agent-secret>
        <p class="warn-note">{{ t('agents.secretHint') }}</p>
        <div class="code-row">
          <code class="code">{{ shown.secret }}</code>
          <NButton size="small" @click="copy(shown.secret)">{{ t('common.copy') }}</NButton>
        </div>
        <p class="hint">{{ t('agents.saveHint', { file: credFile }) }}</p>
        <h3 class="sub">{{ t('agents.snippetRemote') }}</h3>
        <div class="code-row">
          <pre class="code" data-snippet-remote>{{ snippets.remote }}</pre>
          <NButton size="small" @click="copy(snippets.remote)">{{ t('common.copy') }}</NButton>
        </div>
        <h3 class="sub">{{ t('agents.snippetDesktop') }}</h3>
        <p class="hint">{{ t('agents.desktopHint', { file: desktopCredFile }) }}</p>
        <div class="code-row">
          <pre class="code" data-snippet-desktop>{{ snippets.desktop }}</pre>
          <NButton size="small" @click="copy(snippets.desktop)">{{ t('common.copy') }}</NButton>
        </div>
        <h3 class="sub">{{ t('agents.snippetLocal') }}</h3>
        <div class="code-row">
          <pre class="code" data-snippet-local>{{ snippets.local }}</pre>
          <NButton size="small" @click="copy(snippets.local)">{{ t('common.copy') }}</NButton>
        </div>
        <div class="buttons">
          <NButton type="primary" @click="shown = null">{{ t('common.close') }}</NButton>
        </div>
      </div>
    </NModal>
  </div>
</template>

<style scoped>
.agents {
  display: flex;
  flex-direction: column;
}
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  padding: 0.875rem 1.25rem;
}
.hint {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.agents > .hint {
  padding: 0 1.25rem 1rem;
}
.row {
  display: grid;
  grid-template-columns: minmax(10rem, 1fr) minmax(0, 2fr) auto;
  gap: 0.75rem 1.25rem;
  align-items: center;
  padding: 0.875rem 1.25rem;
  border-top: 1px solid var(--line);
}
.main {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.5rem;
  min-width: 0;
}
.name {
  font-weight: 600;
}
.tag {
  padding: 1px 0.5rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-pill);
  font-size: var(--fs-xs);
  color: var(--text-2);
}
.desc {
  flex-basis: 100%;
  font-size: var(--fs-xs);
  color: var(--text-3);
  overflow-wrap: anywhere;
}
.facts {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 0.5rem 1rem;
  margin: 0;
}
.facts dt {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.facts dd {
  margin: 2px 0 0;
  font-size: var(--fs-sm);
  font-variant-numeric: tabular-nums;
}
.actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 0.5rem;
}
.form,
.secret {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  font-size: var(--fs-sm);
}
.buttons {
  display: flex;
  justify-content: flex-end;
  gap: 0.625rem;
}
.error {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--danger);
}
.warn-note {
  margin: 0;
  padding: 0.625rem 0.75rem;
  border: 1px solid var(--warn-line);
  border-radius: var(--r-md);
  background: var(--warn-soft);
  font-size: var(--fs-sm);
}
.sub {
  margin: 0.375rem 0 0;
  font-size: var(--fs-sm);
  font-weight: 600;
}
.code-row {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
}
.code {
  flex: 1 1 auto;
  min-width: 0;
  margin: 0;
  padding: 0.5rem 0.625rem;
  border-radius: var(--r-sm);
  background: var(--terminal-bg);
  color: var(--terminal-text);
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-width: 74.9375em) {
  .row {
    grid-template-columns: minmax(0, 1fr);
  }
  .actions {
    justify-content: flex-start;
  }
}
@media (max-width: 47.9375em) {
  .head,
  .row {
    padding-inline: 1rem;
  }
  .agents > .hint {
    padding-inline: 1rem;
  }
  .facts {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }
}
</style>
