<script setup lang="ts">
// The actions of the page head (design guide 6.4): the primary action (solid
// ink), the others as outlines, stop in the danger outline, and a "more"
// menu with edit, duplicate and delete (unregister for sources that do not
// stop anything). Which buttons exist comes from the unit's capabilities;
// the primary one from `primaryActions`.
import { EllipsisHorizontal } from '@vicons/ionicons5'
import { NButton, NDropdown, NIcon, type DropdownOption } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import type { UnitAction, UnitView } from '@/api/types'
import UnitActionDialog from '@/components/UnitActionDialog.vue'
import { useNarrow } from '@/composables/useNarrow'
import { useUnitActions } from '@/composables/useUnitActions'
import { primaryActions } from '@/status/primary-action'

const props = defineProps<{ unit: UnitView }>()
const emit = defineEmits<{ delete: [] }>()
const { t } = useI18n()
const router = useRouter()
const phone = useNarrow('(max-width: 47.9375em)')
const {
  busy,
  ask,
  alsoBoot,
  withDependencies,
  withDependents,
  restoreIn,
  restoreOffered,
  closable,
  plan,
  request,
  run,
} = useUnitActions(() => props.unit)

const caps = computed(() => new Set(props.unit.capabilities))
const active = computed(() =>
  ['running', 'starting', 'backoff', 'stopping'].includes(props.unit.status.phase),
)
const choice = computed(() => primaryActions(props.unit))
// Only a unit that needs attention gets the solid button; for the others the same action is an outline.
const primary = computed(() => choice.value.primary)
const solid = computed(() => choice.value.emphasis === 'solid')

// Start when it is not running, restart while it is, stop while it runs or
// is meant to run.
const buttons = computed(() => {
  const out: UnitAction[] = []
  // An access path unit keeps only its restart as a main button; the
  // closing actions live in "more" (ADR-0013 section 7), and the deployment
  // may hide them entirely.

  if (caps.value.has('start') && props.unit.status.phase !== 'running') out.push('start')
  if (caps.value.has('restart') && active.value) out.push('restart')
  const closing = isAccessPath.value
  if (
    !closing &&
    caps.value.has('stop') &&
    (active.value || props.unit.status.intent !== 'stopped') &&
    closable.value
  )
    out.push('stop')
  return out
})
const isAccessPath = computed(() => props.unit.unit.spec.access_path === true)

const more = computed<DropdownOption[]>(() => {
  const out: DropdownOption[] = []
  // ADR-0013: a locked access path unit cannot be closed from here, so the
  // delete entry is not offered either.
  if (caps.value.has('edit')) {
    out.push({ key: 'edit', label: t('edit.edit'), props: { 'data-edit': '' } as object })
    out.push({ key: 'duplicate', label: t('edit.duplicate'), props: { 'data-duplicate': '' } as object })
  }
  if (isAccessPath.value && caps.value.has('stop') && closable.value) {
    out.push({ key: 'stop', label: t('action.stop'), props: { 'data-stop': '' } as object })
  }
  if (caps.value.has('delete') && closable.value) {
    if (out.length) out.push({ key: 'd1', type: 'divider' })
    out.push({
      key: 'delete',
      label: props.unit.delete_stops === false ? t('edit.unregister') : t('edit.delete'),
      props: { 'data-delete': '' } as object,
    })
  }
  return out
})

function onMore(key: string): void {
  const [node = '', provider = '', name = ''] = props.unit.id.split('/')
  if (key === 'stop') return request('stop')
  if (key === 'edit') void router.push({ name: 'unit-edit', params: { node, provider, name } })
  else if (key === 'duplicate') void router.push({ name: 'unit-new', query: { from: props.unit.id } })
  else if (key === 'delete') emit('delete')
}

// The danger outline of the stop button (the theme's solid error is for confirmations).
const danger = {
  '--n-text-color': 'var(--danger)',
  '--n-text-color-hover': 'var(--danger)',
  '--n-text-color-pressed': 'var(--danger)',
  '--n-text-color-focus': 'var(--danger)',
  '--n-border': '1px solid var(--danger-line)',
  '--n-border-hover': '1px solid var(--danger)',
  '--n-border-pressed': '1px solid var(--danger)',
  '--n-border-focus': '1px solid var(--danger)',
  '--n-color-hover': 'var(--danger-soft)',
  '--n-color-pressed': 'var(--danger-soft)',
  '--n-color-focus': 'var(--danger-soft)',
}
</script>

<template>
  <div class="head-actions" @click.stop>
    <NButton
      v-for="a in buttons"
      :key="a"
      :size="phone ? 'large' : 'medium'"
      :type="a === primary && solid ? 'primary' : 'default'"
      :style="a === 'stop' ? danger : undefined"
      :disabled="busy !== null"
      :loading="busy === a"
      :data-action="a"
      :data-primary-action="a === primary ? '' : undefined"
      @click="request(a)"
    >
      {{ t(`action.${a}`) }}
    </NButton>
    <NDropdown v-if="more.length" :options="more" trigger="click" placement="bottom-end" @select="onMore">
      <button type="button" class="more" :aria-label="t('detail.moreActions')" data-more-actions>
        <NIcon :component="EllipsisHorizontal" size="1.125rem" />
      </button>
    </NDropdown>
    <p v-if="unit.access && !closable" class="locked" data-access-locked>
      {{ t(`access.blocked.${unit.access.close_blocked_reason}`) }}
    </p>
    <UnitActionDialog
      v-model:also-boot="alsoBoot"
      v-model:with-dependencies="withDependencies"
      v-model:with-dependents="withDependents"
      v-model:restore-in="restoreIn"
      :restore-offered="restoreOffered"
      :plan="plan"
      :unit="unit"
      :ask="ask"
      @cancel="ask = null"
      @confirm="(action, setBoot) => run(action, setBoot)"
    />
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
}
.more {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  padding: 0;
  border: 1px solid var(--line-strong);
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
@media (max-width: 47.9375em) {
  .more {
    width: 2.5rem;
    height: 2.5rem;
  }
}
</style>
