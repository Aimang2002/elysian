<script setup lang="ts">
// A compact, clickable unit row used by the overview and the mobile list.
import { NTag } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { UnitView } from '@/api/types'
import StatusLine from '@/components/StatusLine.vue'
import SyncBadge from '@/components/SyncBadge.vue'
import UnitActions from '@/components/UnitActions.vue'
import FlappingTag from '@/components/FlappingTag.vue'
import { unitRoute } from '@/router'

defineProps<{ unit: UnitView; actions?: boolean }>()
const { t } = useI18n()
</script>

<template>
  <div class="row" :class="`row-${unit.status.sync}`">
    <RouterLink class="main" :to="unitRoute(unit.id)">
      <div class="title">
        <span class="name">{{ unit.unit.metadata.title || unit.unit.metadata.name }}</span>
        <NTag v-if="unit.unit.spec.protected" size="tiny" round :bordered="false">{{
          t('units.protected')
        }}</NTag>
      </div>
      <div class="meta">
        <SyncBadge :status="unit.status" :enabled="unit.unit.spec.enabled" />
        <StatusLine :status="unit.status" />
        <FlappingTag :status="unit.status" />
        <span v-if="unit.status.message && !unit.status.reason_code" class="msg tone-muted">{{
          unit.status.message
        }}</span>
      </div>
    </RouterLink>
    <UnitActions v-if="actions" :unit="unit" />
  </div>
</template>

<style scoped>
.row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--ops-surface);
  border: 1px solid var(--ops-border);
}
.row-drifted {
  border-color: var(--ops-danger);
  border-left-width: 4px;
}
.main {
  color: inherit;
  text-decoration: none;
  min-width: 0;
  flex: 1;
}
.title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
}
.name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 4px;
}
.msg {
  font-size: 12px;
}
@media (max-width: 640px) {
  .row {
    flex-direction: column;
    align-items: stretch;
  }
}
</style>
