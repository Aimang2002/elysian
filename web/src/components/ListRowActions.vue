<script setup lang="ts">
// The actions of a row of the service list (design guide 6.3): one primary
// action from `primaryActions` (none for a unit that is fine) and a "more"
// menu with what else its capabilities allow. Start, stop and restart go
// through the shared confirmation flow.
import { EllipsisHorizontal } from '@vicons/ionicons5'
import { NButton, NDropdown, NIcon, type DropdownOption } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import type { UnitAction, UnitView } from '@/api/types'
import UnitActionDialog from '@/components/UnitActionDialog.vue'
import { useUnitActions } from '@/composables/useUnitActions'
import { primaryActions, type ActionKind } from '@/status/primary-action'

const props = defineProps<{ unit: UnitView }>()
const { t } = useI18n()
const router = useRouter()
const { busy, ask, alsoBoot, withDependencies, withDependents, plan, request, run } = useUnitActions(
  () => props.unit,
)

const caps = computed(() => new Set(props.unit.capabilities))
const active = computed(() =>
  ['running', 'starting', 'backoff', 'stopping'].includes(props.unit.status.phase),
)
const choice = computed(() => primaryActions(props.unit))
const primary = computed(() => choice.value.primary)

const [node = '', provider = '', name = ''] = props.unit.id.split('/')
const detail = (hash?: string) => ({
  name: 'unit',
  params: { node, provider, name },
  ...(hash ? { hash } : {}),
})

// The menu: the job actions the unit allows right now, then its page.
const options = computed<DropdownOption[]>(() => {
  const out: DropdownOption[] = []
  const add = (a: UnitAction) =>
    out.push({ key: a, label: t(`action.${a}`), props: { 'data-action': a } as object })
  if (caps.value.has('start') && props.unit.status.phase !== 'running') add('start')
  if (caps.value.has('restart') && active.value) add('restart')
  if (caps.value.has('stop') && (active.value || props.unit.status.intent !== 'stopped')) add('stop')
  if (out.length) out.push({ key: 'd1', type: 'divider' })
  out.push({ key: 'detail', label: t('primaryAction.detail') })
  return out
})

function pick(key: string): void {
  if (key === 'detail') void router.push(detail())
  else request(key as UnitAction)
}
function main(kind: ActionKind): void {
  if (kind === 'logs') void router.push(detail('#logs'))
  else if (kind === 'detail') void router.push(detail())
  else request(kind)
}
</script>

<template>
  <div class="row-actions" @click.stop>
    <NButton
      v-if="primary"
      size="small"
      :type="choice.emphasis === 'solid' ? 'primary' : 'default'"
      :disabled="busy !== null"
      :loading="busy === primary"
      :data-action="primary"
      data-primary-action
      @click="main(primary)"
    >
      {{
        primary === 'logs' || primary === 'detail' ? t(`primaryAction.${primary}`) : t(`action.${primary}`)
      }}
    </NButton>
    <NDropdown :options="options" trigger="click" placement="bottom-end" @select="pick">
      <button type="button" class="more" :aria-label="t('detail.moreActions')" data-row-more>
        <NIcon :component="EllipsisHorizontal" size="1.125rem" />
      </button>
    </NDropdown>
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
.row-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 0.375rem;
}
.more {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  padding: 0;
  border: 1px solid var(--line-2);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  cursor: pointer;
  transition:
    color var(--ease),
    background var(--ease);
}
.more:hover {
  color: var(--text);
  background: var(--hover);
}
</style>
