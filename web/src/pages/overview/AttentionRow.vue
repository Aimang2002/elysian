<script setup lang="ts">
// One unit that needs attention: status dot, title, source/name, the reason
// as a chip, one line of explanation and at most two buttons (design guide
// sections 6.2 and 8). The first button is the primary action of
// `primaryActions`; it runs through the same confirmations as every other
// start / stop / restart button.
import { NButton } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { UnitView } from '@/api/types'
import AlertMarker from '@/components/AlertMarker.vue'
import UnitActionDialog from '@/components/UnitActionDialog.vue'
import { useNarrow } from '@/composables/useNarrow'
import { useUnitActions } from '@/composables/useUnitActions'
import { unitRoute } from '@/router'
import { describeUnit } from '@/status/describe'
import { present } from '@/status/present'
import { primaryActions, type ActionKind } from '@/status/primary-action'
import StatusDot from '@/ui/StatusDot.vue'

const props = defineProps<{ unit: UnitView }>()
const { t, te } = useI18n()
const phone = useNarrow('(max-width: 47.9375em)')
const { busy, ask, alsoBoot, withDependencies, withDependents, plan, request, run } = useUnitActions(
  () => props.unit,
)

const p = computed(() => present(props.unit))
const detail = computed(() => describeUnit(props.unit, t, te))
const choice = computed(() => primaryActions(props.unit))
const title = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)
const where = computed(() => `${props.unit.unit.spec.provider}/${props.unit.unit.metadata.name}`)

const runs = (k: ActionKind): k is 'start' | 'stop' | 'restart' =>
  k === 'start' || k === 'stop' || k === 'restart'
// Logs open the unit's page at its log section; details open the page.
const target = (k: ActionKind) => {
  const [node = '', provider = '', name = ''] = props.unit.id.split('/')
  return { name: 'unit', params: { node, provider, name }, ...(k === 'logs' ? { hash: '#logs' } : {}) }
}
const buttons = computed(() =>
  (
    [
      [choice.value.primary, true],
      [choice.value.secondary, false],
    ] as const
  ).flatMap(([kind, primary]) => (kind ? [{ kind, primary }] : [])),
)
</script>

<template>
  <div class="row" :data-attention-row="unit.id" :data-state="p.key">
    <StatusDot :tone="p.tone" :size="8" class="dot" />
    <div class="text">
      <span class="line">
        <RouterLink :to="unitRoute(unit.id)" class="title" data-unit-link>{{ title }}</RouterLink>
        <span class="where mono">{{ where }}</span>
        <span class="chip" data-reason-chip>{{ t(p.label) }}</span>
        <AlertMarker :unit="unit.id" />
      </span>
      <span v-if="detail" class="detail" :title="detail">{{ detail }}</span>
    </div>
    <div v-if="buttons.length" class="actions">
      <template v-for="b in buttons" :key="b.kind">
        <NButton
          v-if="runs(b.kind)"
          :type="b.primary ? 'primary' : 'default'"
          :size="phone ? 'large' : 'medium'"
          :disabled="busy !== null"
          :loading="busy === b.kind"
          :data-action="b.kind"
          :data-primary-action="b.primary ? '' : undefined"
          @click="request(b.kind)"
        >
          {{ t(`action.${b.kind}`) }}
        </NButton>
        <RouterLink v-else v-slot="{ href, navigate }" :to="target(b.kind)" custom>
          <NButton
            tag="a"
            :href="href"
            :type="b.primary ? 'primary' : 'default'"
            :size="phone ? 'large' : 'medium'"
            :data-action="b.kind"
            :data-primary-action="b.primary ? '' : undefined"
            @click="navigate"
          >
            {{ t(`primaryAction.${b.kind}`) }}
          </NButton>
        </RouterLink>
      </template>
    </div>
    <UnitActionDialog
      v-model:also-boot="alsoBoot"
      v-model:with-dependencies="withDependencies"
      v-model:with-dependents="withDependents"
      :plan="plan"
      :unit="unit"
      :ask="ask"
      @cancel="ask = null"
      @confirm="(action, setBoot) => run(action, setBoot)"
    />
  </div>
</template>

<style scoped>
.row {
  display: grid;
  grid-template-columns: 0.625rem minmax(0, 1fr) auto;
  align-items: center;
  gap: 0.25rem 0.875rem;
  padding: 1rem 1.25rem;
}
.row + .row {
  border-top: 1px solid var(--line);
}
.dot {
  justify-self: center;
}
.text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.line {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.25rem 0.625rem;
}
.title {
  color: var(--text);
  font-weight: 600;
  text-decoration: none;
}
.title:hover {
  text-decoration: underline;
}
.where {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.chip {
  display: inline-flex;
  align-items: center;
  height: 1.25rem;
  padding: 0 0.375rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-sm);
  font-size: var(--fs-xs);
  color: var(--text-2);
}
.detail {
  font-size: var(--fs-sm);
  color: var(--text-2);
  overflow-wrap: anywhere;
}
.actions {
  display: flex;
  gap: 0.5rem;
}
@media (max-width: 47.9375em) {
  .row {
    grid-template-columns: 0.625rem minmax(0, 1fr);
    gap: 2px 0.625rem;
    padding: 0.875rem 1rem 1rem;
  }
  .actions {
    grid-column: 1 / -1;
    display: grid;
    grid-template-columns: 1fr 1fr;
    margin-top: 0.625rem;
  }
  /* One action: a right-aligned button of its own width, not a full-width bar. */
  .actions:has(> :only-child) {
    display: flex;
    justify-content: flex-end;
  }
  .actions > :only-child {
    min-width: 5.5rem;
  }
  .detail {
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow: hidden;
  }
  .dot {
    align-self: start;
    margin-top: 0.4375rem;
  }
}
</style>
