<script setup lang="ts">
// Settings → notification channels and routes (SPEC-0006 3.4, 3.7): each
// channel with whether its secret is configured (never the secret itself),
// whether it can be used now, its latest delivery and a "send a test"
// button; the panel address used in links, the sentinel note, the routes,
// the quiet hours, and a warning when critical alerts have fewer than two
// usable channels.
import {
  NButton,
  NCheckbox,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useMessage,
} from 'naive-ui'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfirmPop from '@/ui/ConfirmPop.vue'

import { api } from '@/api/client'
import type { ChannelConfig, ChannelView, NotifyChannels, NotifyRoutes, Route } from '@/api/types'
import StateView from '@/components/StateView.vue'
import Notice from '@/ui/Notice.vue'
import StatusDot from '@/ui/StatusDot.vue'
import { ruleLabel } from '@/utils/alerts'
import { errorMessage } from '@/utils/errors'
import { formatPoint } from '@/utils/format'

const { t, te } = useI18n()
const message = useMessage()

const channels = ref<NotifyChannels | null>(null)
const routes = ref<NotifyRoutes | null>(null)
const loading = ref(false)
const error = ref<unknown>(null)
const testing = ref<string | null>(null)
const now = Date.now()

async function load(): Promise<void> {
  loading.value = true
  try {
    const [c, r] = await Promise.all([api.getChannels(), api.getRoutes()])
    channels.value = c
    routes.value = r
    resetDrafts()
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
onMounted(load)

// --- channels ------------------------------------------------------------------
function typeLabel(type: string): string {
  return te(`notify.types.${type}`) ? t(`notify.types.${type}`) : type
}
function lastText(c: ChannelView): string {
  const s = c.status
  if (!s.last_at) return t('notify.never')
  const time = formatPoint(s.last_at, t, now)
  return s.last_ok ? t('notify.lastOk', { time }) : t('notify.lastFail', { time, error: s.last_error ?? '' })
}
function reasonText(c: ChannelView): string {
  const r = c.unavailable_reason
  return r && te(`notify.reasons.${r}`) ? t(`notify.reasons.${r}`) : (r ?? '')
}

async function test(c: ChannelView): Promise<void> {
  testing.value = c.name
  try {
    const r = await api.testChannel(c.name)
    if (r.ok) message.success(t('notify.testOk', { name: c.name }))
    else {
      const why =
        r.reason && te(`notify.reasons.${r.reason}`) ? t(`notify.reasons.${r.reason}`) : (r.error ?? '')
      message.error(t('notify.testFail', { name: c.name, error: why }))
    }
    channels.value = await api.getChannels()
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    testing.value = null
  }
}

const meta = ref({ public_url: '', sentinel_note: '' })
const savingChannels = ref(false)

function plain(c: ChannelView | ChannelConfig): ChannelConfig {
  const out: ChannelConfig = { name: c.name, type: c.type }
  for (const k of ['url', 'secret_ref', 'user_id', 'group_id', 'depends_on_unit'] as const)
    if (c[k]) out[k] = c[k]
  if (c.disabled) out.disabled = true
  return out
}

async function putChannels(list: ChannelConfig[]): Promise<boolean> {
  savingChannels.value = true
  try {
    channels.value = await api.putChannels({ channels: list, ...meta.value })
    routes.value = await api.getRoutes()
    message.success(t('notify.saved'))
    return true
  } catch (e) {
    message.error(errorMessage(e, t, te))
    return false
  } finally {
    savingChannels.value = false
  }
}

const editing = ref<ChannelConfig | null>(null)
const editingIndex = ref(-1)
const typeOptions = computed(() =>
  (channels.value?.kinds ?? []).map((k) => ({ value: k, label: typeLabel(k) })),
)

function edit(i: number): void {
  const list = channels.value?.channels ?? []
  editingIndex.value = i
  editing.value = i >= 0 && list[i] ? plain(list[i]) : { name: '', type: 'bark' }
}
async function saveEdit(): Promise<void> {
  if (!editing.value || !channels.value) return
  const list = channels.value.channels.map(plain)
  if (editingIndex.value >= 0) list[editingIndex.value] = plain(editing.value)
  else list.push(plain(editing.value))
  if (await putChannels(list)) editing.value = null
}
async function remove(i: number): Promise<void> {
  if (!channels.value) return
  const list = channels.value.channels.map(plain).filter((_, j) => j !== i)
  await putChannels(list)
}
async function saveMeta(): Promise<void> {
  if (!channels.value) return
  await putChannels(channels.value.channels.map(plain))
}

// --- routes ----------------------------------------------------------------------
const routeDraft = ref<Route[]>([])
const quiet = ref({ enabled: true, start: '23:00', end: '08:00' })
const savingRoutes = ref(false)
function resetDrafts(): void {
  meta.value = {
    public_url: channels.value?.public_url ?? '',
    sentinel_note: channels.value?.sentinel_note ?? '',
  }
  routeDraft.value = JSON.parse(JSON.stringify(routes.value?.routes ?? [])) as Route[]
  quiet.value = { ...(routes.value?.quiet_hours ?? { enabled: false, start: '23:00', end: '08:00' }) }
}
const channelOptions = computed(() =>
  (channels.value?.channels ?? []).map((c) => ({ value: c.name, label: c.name })),
)
function matchText(r: Route): string {
  const parts: string[] = []
  const sep = t('alerts.listSep')
  if (r.match.severities?.length)
    parts.push(
      t('notify.matchSeverity', { list: r.match.severities.map((s) => t(`alerts.severity.${s}`)).join(sep) }),
    )
  if (r.match.rules?.length)
    parts.push(t('notify.matchRule', { list: r.match.rules.map((x) => ruleLabel(x, t, te)).join(sep) }))
  for (const k of ['providers', 'units'] as const) if (r.match[k]?.length) parts.push(r.match[k]!.join(sep))
  return parts.length ? parts.join(' · ') : t('notify.matchAll')
}
async function saveRoutes(): Promise<void> {
  savingRoutes.value = true
  try {
    routes.value = await api.putRoutes({ routes: routeDraft.value, quiet_hours: quiet.value })
    resetDrafts()
    message.success(t('notify.saved'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    savingRoutes.value = false
  }
}
</script>

<template>
  <StateView :loading="loading && !channels" :error="channels ? null : error" @retry="load">
    <template v-if="channels && routes">
      <p class="hint pad">{{ t('notify.channelsHint') }}</p>
      <Notice v-if="channels.secrets_problem" tone="danger" class="note">{{
        t('notify.secretsProblem', { problem: channels.secrets_problem })
      }}</Notice>
      <Notice v-if="channels.config_problem" tone="warn" class="note">{{
        t('notify.configProblem', { problem: channels.config_problem })
      }}</Notice>

      <div class="channels">
        <div v-for="(c, i) in channels.channels" :key="c.name" class="channel" :data-channel="c.name">
          <div class="who">
            <span class="cname"
              ><StatusDot :tone="c.available ? 'ok' : 'warn'" :size="7" /> {{ c.name }}
              <span class="ctype">{{ typeLabel(c.type) }}</span></span
            >
            <span class="facts">
              <NTag
                v-if="c.secret_configured !== undefined"
                size="tiny"
                :type="c.secret_configured ? 'success' : 'warning'"
                :bordered="false"
                data-secret-state
                >{{ c.secret_configured ? t('notify.secretConfigured') : t('notify.secretMissing') }}</NTag
              >
              <span :class="c.available ? 'tone-ok' : 'tone-warn'" data-available>{{
                c.available ? t('notify.available') : reasonText(c)
              }}</span>
              <span v-if="c.depends_on_unit" class="mono dep">{{
                t('notify.dependsOn', { unit: c.depends_on_unit })
              }}</span>
            </span>
            <span class="last" :class="{ fail: c.status.last_at && !c.status.last_ok }" data-last-result>{{
              lastText(c)
            }}</span>
          </div>
          <div class="acts">
            <NButton size="small" :loading="testing === c.name" data-channel-test @click="test(c)">{{
              t('notify.test')
            }}</NButton>
            <NButton size="small" quaternary @click="edit(i)">{{ t('notify.edit') }}</NButton>
            <ConfirmPop :text="t('notify.removeConfirm', { name: c.name })" @confirm="remove(i)">
              <template #trigger>
                <NButton size="small" quaternary type="error">{{ t('notify.remove') }}</NButton>
              </template>
            </ConfirmPop>
          </div>
        </div>
      </div>
      <div class="pad row-end">
        <NButton size="small" data-channel-add @click="edit(-1)">{{ t('notify.add') }}</NButton>
      </div>

      <NForm class="pad meta" label-placement="top" @submit.prevent>
        <NFormItem :label="t('notify.publicUrl')">
          <NInput v-model:value="meta.public_url" :placeholder="t('notify.publicUrlHint')" class="mono" />
        </NFormItem>
        <NFormItem :label="t('notify.sentinel')">
          <NInput
            v-model:value="meta.sentinel_note"
            type="textarea"
            :autosize="{ minRows: 2 }"
            :placeholder="t('notify.sentinelHint')"
          />
        </NFormItem>
        <NButton size="small" type="primary" :loading="savingChannels" @click="saveMeta">{{
          t('notify.saveChannels')
        }}</NButton>
      </NForm>

      <h3 class="sub pad">{{ t('notify.routesTitle') }}</h3>
      <Notice v-for="w in routes.warnings" :key="w.route" tone="warn" class="note" data-route-warning>{{
        t('notify.criticalSingle', { route: w.route, n: w.available })
      }}</Notice>
      <div class="routes">
        <div v-for="r in routeDraft" :key="r.name" class="route" :data-route="r.name">
          <span class="rname mono">{{ r.name }}</span>
          <span class="rmatch">{{ matchText(r) }}</span>
          <NSelect v-model:value="r.channels" multiple size="small" :options="channelOptions" class="rsel" />
        </div>
      </div>
      <div class="pad quiet">
        <label class="ctl"
          ><NSwitch v-model:value="quiet.enabled" data-quiet-enabled />
          <span>{{ t('notify.quiet') }}</span></label
        >
        <label class="ctl"
          ><span class="lbl">{{ t('notify.quietFrom') }}</span
          ><NInput v-model:value="quiet.start" size="small" class="hhmm mono"
        /></label>
        <label class="ctl"
          ><span class="lbl">{{ t('notify.quietTo') }}</span
          ><NInput v-model:value="quiet.end" size="small" class="hhmm mono"
        /></label>
        <span class="hint">{{ t('notify.quietHint', { tz: routes.time_zone }) }}</span>
        <NButton size="small" type="primary" :loading="savingRoutes" class="save" @click="saveRoutes">{{
          t('notify.saveRoutes')
        }}</NButton>
      </div>
    </template>

    <NModal
      :show="editing !== null"
      preset="card"
      :title="t('notify.editTitle')"
      :style="{ width: 'min(32.5rem, calc(100vw - 2rem))' }"
      @close="editing = null"
    >
      <NForm v-if="editing" label-placement="top" @submit.prevent>
        <NFormItem :label="t('notify.fields.name')">
          <NInput v-model:value="editing.name" class="mono" />
        </NFormItem>
        <NFormItem :label="t('notify.fields.type')">
          <NSelect v-model:value="editing.type" :options="typeOptions" />
        </NFormItem>
        <NFormItem :label="t('notify.fields.url')">
          <NInput v-model:value="editing.url" class="mono" :placeholder="t('notify.fields.urlHint')" />
        </NFormItem>
        <NFormItem :label="t('notify.fields.secret_ref')">
          <NInput
            v-model:value="editing.secret_ref"
            class="mono"
            :placeholder="t('notify.fields.secretHint')"
          />
        </NFormItem>
        <template v-if="editing.type === 'qq'">
          <NFormItem :label="t('notify.fields.user_id')">
            <NInput v-model:value="editing.user_id" class="mono" />
          </NFormItem>
          <NFormItem :label="t('notify.fields.group_id')">
            <NInput v-model:value="editing.group_id" class="mono" />
          </NFormItem>
        </template>
        <NFormItem :label="t('notify.fields.depends_on_unit')">
          <NInput
            v-model:value="editing.depends_on_unit"
            class="mono"
            :placeholder="t('notify.fields.dependsHint')"
          />
        </NFormItem>
        <NCheckbox v-model:checked="editing.disabled">{{ t('notify.fields.disabled') }}</NCheckbox>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="editing = null">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="savingChannels" @click="saveEdit">{{ t('common.save') }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </StateView>
</template>

<style scoped>
.pad {
  margin: 0;
  padding: 0.75rem 1.25rem;
}
.hint {
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.note {
  margin: 0 1.25rem 0.75rem;
}
.channel {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem 1rem;
  padding: 0.75rem 1.25rem;
  border-top: 1px solid var(--line);
}
.who {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}
.cname {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  font-weight: 600;
}
.ctype {
  font-size: var(--fs-xs);
  font-weight: 400;
  color: var(--text-3);
}
.facts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.625rem;
  font-size: var(--fs-sm);
}
.tone-ok {
  color: var(--ok);
}
.tone-warn {
  color: var(--warn);
}
.dep {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.last {
  font-size: var(--fs-xs);
  color: var(--text-3);
  overflow-wrap: anywhere;
}
.last.fail {
  color: var(--danger);
}
.acts {
  display: flex;
  gap: 0.375rem;
}
.row-end {
  display: flex;
  justify-content: flex-end;
  border-top: 1px solid var(--line);
}
.meta {
  max-width: 40rem;
}
.sub {
  border-top: 1px solid var(--line);
  font-size: var(--fs-md);
  font-weight: 600;
}
.route {
  display: grid;
  grid-template-columns: 8.75rem minmax(0, 1fr) minmax(12.5rem, 20rem);
  align-items: center;
  gap: 0.5rem 1rem;
  padding: 0.625rem 1.25rem;
  border-top: 1px solid var(--line);
}
.rmatch {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.quiet {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 0.625rem 1rem;
  border-top: 1px solid var(--line);
}
.ctl {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: var(--fs-sm);
}
.ctl:first-child {
  flex-direction: row;
  align-items: center;
  gap: 0.5rem;
}
.lbl {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.hhmm {
  width: 5rem;
}
.save {
  margin-left: auto;
}
@media (max-width: 47.9375em) {
  .pad,
  .channel,
  .route {
    padding-inline: 1rem;
  }
  .note {
    margin-inline: 1rem;
  }
  .route {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
