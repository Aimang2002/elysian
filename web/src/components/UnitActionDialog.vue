<script setup lang="ts">
// The confirmation of stopping a unit, or of starting one that does not
// start on boot (with the "also turn start-on-boot off / on" choice), and
// what the action reaches beyond the unit: dependencies brought along
// (start, ticked by default) or running dependents (stop), with the
// warnings of the server's dry-run plan.
import { NButton, NCheckbox, NModal, NSpace } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { Job, UnitView } from '@/api/types'
import { NSelect } from 'naive-ui'
import PlanNotes from '@/components/PlanNotes.vue'
import { bootSettingLabel } from '@/utils/messages'

const props = defineProps<{
  unit: UnitView
  ask: 'start' | 'stop' | null
  plan?: Job | null
  /** ADR-0013: stopping an access path unit at the confirm level may restore it later. */
  restoreOffered?: boolean
}>()
const alsoBoot = defineModel<boolean>('alsoBoot', { required: true })
const withDependencies = defineModel<boolean>('withDependencies', { default: true })
const withDependents = defineModel<boolean>('withDependents', { default: false })
const restoreIn = defineModel<string>('restoreIn', { default: '' })
// The dependency option matters only when there are dependencies (start)
// or dependents (stop) the plan mentions.
const hasDeps = computed(() => (props.unit.unit.spec.depends_on?.length ?? 0) > 0)
const planTouches = computed(
  () =>
    (props.plan?.plan?.layers ?? []).some((l) => l.some((s) => s.added)) ||
    (props.plan?.plan?.warnings?.length ?? 0) > 0,
)
const emit = defineEmits<{ cancel: []; confirm: [action: 'start' | 'stop', setBoot: boolean] }>()
const { t, te } = useI18n()

const enabled = computed(() => props.unit.unit.spec.enabled === true)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)
const setting = computed(() => props.unit.status.boot_setting)
// The restore choices; the timer is held by systemd, not by this panel.
const restoreOptions = computed(() => [
  { label: t('access.restoreOff'), value: '' },
  { label: t('access.restoreIn', { count: 5 }), value: '5m' },
  { label: t('access.restoreIn', { count: 10 }), value: '10m' },
  { label: t('access.restoreIn', { count: 30 }), value: '30m' },
])
const restoreHint = computed(() => (restoreIn.value ? t('access.restoreHint') : ''))
</script>

<template>
  <NModal
    :show="ask !== null"
    preset="card"
    :title="ask === 'stop' ? t('boot.stopTitle', { unit: name }) : t('boot.startTitle', { unit: name })"
    style="max-width: 27.5rem"
    @close="emit('cancel')"
    @mask-click="emit('cancel')"
    @esc="emit('cancel')"
  >
    <div data-action-dialog>
      <template v-if="ask === 'stop'">
        <p>{{ t('boot.stopText') }}</p>
        <NCheckbox v-if="enabled" v-model:checked="alsoBoot" data-also-boot>{{
          t('boot.alsoDisable')
        }}</NCheckbox>
        <p v-if="enabled && !alsoBoot" class="tone-muted hint">{{ t('boot.stopHeldHint') }}</p>
        <p
          v-if="enabled && alsoBoot && setting && setting.off_value !== setting.value"
          class="tone-warn hint"
          data-setting-hint
        >
          {{
            t('boot.alsoSetting', {
              kind: bootSettingLabel(setting.kind, t, te),
              from: setting.value,
              to: setting.off_value,
            })
          }}
        </p>
        <NCheckbox
          v-if="planTouches || withDependents"
          v-model:checked="withDependents"
          class="dep"
          data-with-dependents
          >{{ t('plan.withDependents') }}</NCheckbox
        >
        <div v-if="restoreOffered" class="restore" data-restore-option>
          <span class="label">{{ t('access.restore') }}</span>
          <NSelect v-model:value="restoreIn" :options="restoreOptions" size="small" class="select" />
          <p v-if="restoreHint" class="tone-muted hint">{{ restoreHint }}</p>
        </div>
      </template>
      <template v-else>
        <p>{{ t('boot.startText') }}</p>
        <NCheckbox v-model:checked="alsoBoot" data-also-boot>{{ t('boot.alsoEnable') }}</NCheckbox>
        <p
          v-if="alsoBoot && setting && setting.on_value !== setting.value"
          class="tone-warn hint"
          data-setting-hint
        >
          {{
            t('boot.alsoSetting', {
              kind: bootSettingLabel(setting.kind, t, te),
              from: setting.value,
              to: setting.on_value,
            })
          }}
        </p>
        <NCheckbox v-if="hasDeps" v-model:checked="withDependencies" class="dep" data-with-dependencies>{{
          t('plan.withDependencies')
        }}</NCheckbox>
      </template>
      <PlanNotes :job="plan ?? null" />
    </div>
    <template #footer>
      <NSpace justify="end">
        <NButton @click="emit('cancel')">{{ t('common.cancel') }}</NButton>
        <NButton
          :type="ask === 'stop' ? 'error' : 'primary'"
          data-action-confirm
          @click="ask && emit('confirm', ask, alsoBoot)"
        >
          {{ ask ? t(`action.${ask}`) : '' }}
        </NButton>
      </NSpace>
    </template>
  </NModal>
</template>

<style scoped>
.hint {
  font-size: var(--fs-xs);
}
.dep {
  display: flex;
  margin-top: 0.5rem;
}
.restore {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  margin-top: 0.75rem;
}
.restore .label {
  font-size: var(--fs-sm);
}
.restore .select {
  width: 10rem;
}
.restore .hint {
  flex-basis: 100%;
  margin: 0;
}
</style>
