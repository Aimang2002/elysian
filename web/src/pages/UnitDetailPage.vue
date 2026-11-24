<script setup lang="ts">
import { NAlert, NCard, NTabPane, NTabs, NTag } from 'naive-ui'
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import EventTimeline from '@/components/EventTimeline.vue'
import LogViewer from '@/components/LogViewer.vue'
import StateView from '@/components/StateView.vue'
import StatusLine from '@/components/StatusLine.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import UnitActions from '@/components/UnitActions.vue'
import YamlView from '@/components/YamlView.vue'
import { panelFor } from '@/panels/registry'
import { useUnitsStore } from '@/stores/units'

const props = defineProps<{ node: string; provider: string; name: string }>()
const store = useUnitsStore()
const { t } = useI18n()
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
              <SyncBadge :sync="unit.status.sync" size="large" />
              <StatusLine :status="unit.status" />
              <NTag v-if="unit.status.adopted" size="small" :bordered="false">{{ t('units.adopted') }}</NTag>
            </div>
          </div>
          <UnitActions :unit="unit" size="medium" />
        </header>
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
