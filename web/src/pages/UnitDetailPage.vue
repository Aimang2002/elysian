<script setup lang="ts">
// The service page (design guide 6.4): head with the ID and the actions, the
// readout strip, the resource card, the log card next to the source's own
// card (the panel registry), and the folded technical details inside it.
import { NButton, NIcon, NModal, NSpace, NTag, useMessage } from 'naive-ui'
import { OpenOutline } from '@vicons/ionicons5'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import StateView from '@/components/StateView.vue'
import { panelFor } from '@/panels'
import { present } from '@/status/present'
import { useMetaStore } from '@/stores/meta'
import { useUnitsStore } from '@/stores/units'
import Card from '@/ui/Card.vue'
import PageHead from '@/ui/PageHead.vue'
import StatusDot from '@/ui/StatusDot.vue'
import { errorMessage } from '@/utils/errors'
import { formatSpan } from '@/utils/format'
import { capabilityNoteText } from '@/utils/messages'

import HeadActions from './detail/HeadActions.vue'
import LogsCard from './detail/LogsCard.vue'
import MetricsCard from './detail/MetricsCard.vue'
import ReadoutStrip from './detail/ReadoutStrip.vue'

const props = defineProps<{ node: string; provider: string; name: string }>()
const store = useUnitsStore()
const meta = useMetaStore()
const router = useRouter()
const route = useRoute()
const message = useMessage()
const { t, te } = useI18n()
const askDelete = ref(false)
const deleting = ref(false)
const restarting = ref(false)

async function remove(): Promise<void> {
  if (!unit.value) return
  deleting.value = true
  try {
    await api.deleteUnit(unit.value.id)
    message.success(
      t(unit.value.delete_stops === false ? 'edit.unregistered' : 'edit.deleted', {
        unit: unit.value.unit.metadata.name,
      }),
    )
    askDelete.value = false
    await router.push({ name: 'units' })
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else message.error(errorMessage(e, t, te))
  } finally {
    deleting.value = false
  }
}

async function restartNow(): Promise<void> {
  if (!unit.value) return
  restarting.value = true
  try {
    await store.act(unit.value.id, 'restart')
    message.success(t('action.restarted', { unit: unit.value.unit.metadata.name }))
  } catch (e) {
    if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
    else message.error(errorMessage(e, t, te))
  } finally {
    restarting.value = false
  }
}

const id = computed(() => `${props.node}/${props.provider}/${props.name}`)
const unit = computed(() => store.units[id.value])
const panel = computed(() => (unit.value ? panelFor(unit.value.unit.spec.provider) : null))
const title = computed(() => unit.value?.unit.metadata.title || unit.value?.unit.metadata.name || '')
const sourceTitle = computed(() => (unit.value ? meta.displayOf(unit.value.unit.spec.provider).title : ''))
const pres = computed(() => (unit.value ? present(unit.value) : null))
// One line per distinct explanation: a note given for several capabilities
// (a read-only system unit) is said once.
const noteTexts = computed(() => [
  ...new Set((unit.value?.status.capability_notes ?? []).map((n) => capabilityNoteText(n, t, te))),
])

const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const uptime = computed(() => {
  const at = unit.value?.status.started_at ? Date.parse(unit.value.status.started_at) : NaN
  return unit.value?.status.phase === 'running' && !Number.isNaN(at) && at > 946684800000
    ? t('describe.uptime', { span: formatSpan((now.value - at) / 1000, t) })
    : ''
})

watch(
  id,
  (v) => {
    if (store.loaded && !store.units[v]) void store.refreshUnit(v)
  },
  { immediate: true },
)
void meta.load()

// "#logs" (the overview's 查看日志) brings the logs card into view and focuses it.
const logs = ref<InstanceType<typeof LogsCard> | null>(null)
watch(
  [() => route.hash, () => unit.value?.id],
  async ([hash, uid]) => {
    if (hash !== '#logs' || !uid) return
    await nextTick()
    await logs.value?.focusLogs()
  },
  { immediate: true, flush: 'post' },
)
</script>

<template>
  <div class="detail">
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && !unit"
      :empty-text="t('detail.notFound')"
      @retry="store.resync()"
    >
      <template v-if="unit && pres">
        <PageHead :crumb="`${t('nav.units')} / ${sourceTitle}`" :title="title">
          <template #aside>
            <span class="id mono">{{ unit.id }}</span>
            <NTag v-if="unit.unit.spec.protected" size="small" round :bordered="false">{{
              t('units.protected')
            }}</NTag>
            <NTag v-if="unit.status.adopted" size="small" :bordered="false">{{ t('units.adopted') }}</NTag>
          </template>
          <template #summary>
            <span class="summary" data-detail-summary
              ><StatusDot :tone="pres.tone" /><span>{{ t(pres.label) }}</span
              ><span>· {{ unit.unit.spec.enabled ? t('detail.sub.bootOn') : t('detail.sub.bootOff') }}</span
              ><span v-if="uptime">· {{ uptime }}</span></span
            >
          </template>
          <template #actions>
            <HeadActions :unit="unit" @delete="askDelete = true" />
          </template>
        </PageHead>
        <div v-if="unit.unit.spec.links?.length" class="links" data-links>
          <a
            v-for="l in unit.unit.spec.links"
            :key="l.url"
            :href="l.url"
            target="_blank"
            rel="noopener noreferrer"
            class="link"
          >
            <NIcon :component="OpenOutline" size="0.875rem" aria-hidden="true" />
            {{ l.title || l.url }}
          </a>
        </div>

        <Card v-if="unit.status.restart_required" tone="warn" data-restart-required>
          <div class="restart">
            <span>{{ t('restart.required') }}</span>
            <NButton size="small" type="primary" :loading="restarting" data-restart-now @click="restartNow">{{
              t('restart.now')
            }}</NButton>
          </div>
        </Card>
        <Card v-if="noteTexts.length" data-capability-notes>
          <div class="notes">
            <div v-for="text in noteTexts" :key="text">
              {{ text }}
            </div>
          </div>
        </Card>

        <ReadoutStrip :unit="unit" :now="now" />
        <MetricsCard :unit="unit" />

        <div class="grid">
          <LogsCard ref="logs" :unit="unit" />
          <Card class="source" :aria-label="t('detail.sourceCard')" data-source-card>
            <div class="source-body"><component :is="panel" :unit="unit" /></div>
          </Card>
        </div>

        <NModal
          :show="askDelete"
          preset="card"
          :title="unit.delete_stops === false ? t('edit.unregisterTitle') : t('edit.deleteTitle')"
          style="max-width: 27.5rem"
          @close="askDelete = false"
        >
          <p data-delete-text>
            {{ unit.delete_stops === false ? t('edit.unregisterText') : t('edit.deleteText') }}
          </p>
          <template #footer>
            <NSpace justify="end">
              <NButton @click="askDelete = false">{{ t('common.cancel') }}</NButton>
              <NButton type="error" :loading="deleting" data-delete-confirm @click="remove">{{
                unit.delete_stops === false ? t('edit.unregister') : t('edit.delete')
              }}</NButton>
            </NSpace>
          </template>
        </NModal>
      </template>
    </StateView>
  </div>
</template>

<style scoped>
.detail {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.id {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.summary {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.5rem;
}
.links {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 0.875rem;
  margin-top: -0.5rem;
}
.link {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  font-size: var(--fs-sm);
}
.notes {
  padding: 0.75rem 1.25rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.restart {
  padding: 0.625rem 1.25rem;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  flex-wrap: wrap;
}
.grid {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(16.25rem, 1fr);
  gap: var(--card-gap);
  align-items: start;
}
.source-body {
  padding: 0.25rem 1.125rem 0.875rem;
}
@media (max-width: 56.1875em) {
  .grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 47.9375em) {
  .detail {
    gap: 0.875rem;
  }
}
</style>
