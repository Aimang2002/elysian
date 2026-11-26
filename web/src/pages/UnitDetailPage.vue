<script setup lang="ts">
import { NAlert, NButton, NCard, NIcon, NModal, NSpace, NTabPane, NTabs, NTag, useMessage } from 'naive-ui'
import { OpenOutline } from '@vicons/ionicons5'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import BootToggle from '@/components/BootToggle.vue'
import { errorMessage } from '@/utils/errors'

import EventTimeline from '@/components/EventTimeline.vue'
import LogViewer from '@/components/LogViewer.vue'
import StateView from '@/components/StateView.vue'
import StatusLine from '@/components/StatusLine.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import UnitActions from '@/components/UnitActions.vue'
import YamlView from '@/components/YamlView.vue'
import { panelFor } from '@/panels'
import { capabilityNoteText } from '@/utils/messages'
import { useUnitsStore } from '@/stores/units'

const props = defineProps<{ node: string; provider: string; name: string }>()
const store = useUnitsStore()
const router = useRouter()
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

watch(
  id,
  (v) => {
    if (store.loaded && !store.units[v]) void store.refreshUnit(v)
  },
  { immediate: true },
)
</script>

<template>
  <div class="page">
    <StateView
      :loading="!store.loaded && store.loading"
      :error="!store.loaded ? store.error : null"
      :empty="store.loaded && !unit"
      :empty-text="t('detail.notFound')"
      @retry="store.resync()"
    >
      <template v-if="unit">
        <NAlert v-if="store.outage" type="warning" class="block" :show-icon="true">{{
          t('conn.staleBanner')
        }}</NAlert>
        <header class="head block">
          <div>
            <h1>
              {{ unit.unit.metadata.title || unit.unit.metadata.name }}
              <NTag v-if="unit.unit.spec.protected" size="small" round :bordered="false">{{
                t('units.protected')
              }}</NTag>
            </h1>
            <div class="mono tone-muted id">{{ unit.id }}</div>
            <div class="status">
              <SyncBadge :status="unit.status" size="large" />
              <StatusLine :status="unit.status" />
              <NTag v-if="unit.status.adopted" size="small" :bordered="false">{{ t('units.adopted') }}</NTag>
              <BootToggle :unit="unit" label />
            </div>
            <div v-if="unit.unit.spec.links?.length" class="links" data-links>
              <a
                v-for="l in unit.unit.spec.links"
                :key="l.url"
                :href="l.url"
                target="_blank"
                rel="noopener noreferrer"
                class="link"
              >
                <NIcon :component="OpenOutline" :size="14" aria-hidden="true" />
                {{ l.title || l.url }}
              </a>
            </div>
          </div>
          <div class="head-actions">
            <UnitActions :unit="unit" size="medium" />
            <NSpace :size="6">
              <RouterLink
                v-if="unit.capabilities.includes('edit')"
                :to="{ name: 'unit-edit', params: { node, provider, name } }"
              >
                <NButton size="small" secondary data-edit>{{ t('edit.edit') }}</NButton>
              </RouterLink>
              <RouterLink
                v-if="unit.capabilities.includes('edit')"
                :to="{ name: 'unit-new', query: { from: unit.id } }"
              >
                <NButton size="small" secondary data-duplicate>{{ t('edit.duplicate') }}</NButton>
              </RouterLink>
              <NButton
                v-if="unit.capabilities.includes('delete')"
                size="small"
                type="error"
                secondary
                data-delete
                @click="askDelete = true"
              >
                {{ unit.delete_stops === false ? t('edit.unregister') : t('edit.delete') }}
              </NButton>
            </NSpace>
          </div>
        </header>
        <NAlert
          v-if="unit.status.restart_required"
          type="warning"
          class="block"
          :show-icon="true"
          data-restart-required
        >
          <div class="restart">
            <span>{{ t('restart.required') }}</span>
            <NButton size="small" type="primary" :loading="restarting" data-restart-now @click="restartNow">{{
              t('restart.now')
            }}</NButton>
          </div>
        </NAlert>
        <NModal
          :show="askDelete"
          preset="card"
          :title="unit.delete_stops === false ? t('edit.unregisterTitle') : t('edit.deleteTitle')"
          style="max-width: 440px"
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
        <NAlert
          v-if="unit.status.capability_notes?.length"
          type="info"
          class="block"
          :show-icon="true"
          data-capability-notes
        >
          <div v-for="(n, i) in unit.status.capability_notes" :key="i">
            {{ capabilityNoteText(n, t, te) }}
          </div>
        </NAlert>
        <div class="grid">
          <NCard size="small" class="facts">
            <component :is="panel" :unit="unit" />
          </NCard>
          <NCard size="small" class="tabs">
            <NTabs
              type="line"
              :default-value="unit.capabilities.includes('logs') ? 'logs' : 'events'"
              animated
            >
              <NTabPane v-if="unit.capabilities.includes('logs')" name="logs" :tab="t('detail.tabs.logs')">
                <LogViewer :key="unit.id" :unit-id="unit.id" />
              </NTabPane>
              <NTabPane name="events" :tab="t('detail.tabs.events')">
                <EventTimeline :key="unit.id" :unit-id="unit.id" />
              </NTabPane>
              <NTabPane name="config" :tab="t('detail.tabs.config')">
                <p class="tone-muted hint">{{ t('config.hint') }}</p>
                <YamlView :value="unit.unit" />
              </NTabPane>
            </NTabs>
          </NCard>
        </div>
      </template>
    </StateView>
  </div>
</template>

<style scoped>
.block {
  margin-bottom: 14px;
}
.head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  flex-wrap: wrap;
}
h1 {
  font-size: 20px;
  margin: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}
.id {
  font-size: 12px;
  margin: 2px 0 8px;
}
.status {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.head-actions {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
}
.links {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 8px;
}
.link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
}
.restart {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.grid {
  display: grid;
  grid-template-columns: minmax(260px, 340px) minmax(0, 1fr);
  gap: 14px;
  align-items: start;
}
.hint {
  font-size: 13px;
}
@media (max-width: 900px) {
  .grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
