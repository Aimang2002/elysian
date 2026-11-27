// Starting, stopping and restarting a unit from a button: the confirmation
// rules and the result messages, shared by every place that offers these
// buttons (the unit's own page, the list, the overview's attention rows).
// Stop always asks first ("also turn off start-on-boot"); starting a unit
// that does not start on boot offers "also turn it on". What a button may
// do is decided by the caller from the unit's capabilities.
import { useMessage } from 'naive-ui'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import { api } from '@/api/client'
import type { Job, UnitAction, UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { addedNames, nameOf } from '@/utils/plan'
import { errorMessage } from '@/utils/errors'

export function useUnitActions(unit: () => UnitView) {
  const store = useUnitsStore()
  const message = useMessage()
  const { t, te } = useI18n()
  const busy = ref<UnitAction | null>(null)
  const ask = ref<'start' | 'stop' | null>(null)
  const alsoBoot = ref(false)
  // SPEC-0005 3.2: starting brings along dependencies that are not running
  // (ticked by default); stopping only warns about running dependents
  // unless ticked. The dialog shows the server's dry-run plan for them.
  const withDependencies = ref(true)
  const withDependents = ref(false)
  const plan = ref<Job | null>(null)
  const enabled = computed(() => unit().unit.spec.enabled === true)

  async function preview(): Promise<void> {
    const action = ask.value
    if (!action) return
    try {
      const j = await api.unitAction(unit().id, action, {
        dryRun: true,
        withDependencies: withDependencies.value,
        withDependents: withDependents.value,
      })
      if (ask.value === action) plan.value = j
    } catch {
      plan.value = null
    }
  }
  watch([ask, withDependencies, withDependents], () => {
    plan.value = null
    void preview()
  })

  /** A button was clicked: run now, or open the confirmation first. */
  function request(action: UnitAction): void {
    if (action === 'stop' || (action === 'start' && !enabled.value)) {
      alsoBoot.value = false
      withDependencies.value = true
      withDependents.value = false
      ask.value = action as 'start' | 'stop'
      return
    }
    withDependencies.value = true
    withDependents.value = false
    void run(action, false)
  }

  async function run(action: UnitAction, setBoot: boolean): Promise<void> {
    ask.value = null
    busy.value = action
    try {
      const job = await store.act(unit().id, action, {
        setBoot,
        withDependencies: action === 'start' && withDependencies.value,
        withDependents: action === 'stop' && withDependents.value,
      })
      const own = nameOf(unit().id)
      const deps = addedNames(job, 'dependency').filter((n) => n !== own)
      // The names come from the job's plan, never from the client's guess
      // (SPEC-0005 3.2): the message says which units the start brought along.
      if (action === 'start' && deps.length)
        message.success(t('action.startedWithDeps', { unit: own, deps: deps.join('、') }))
      else
        message.success(
          t(`action.${action === 'start' ? 'started' : action === 'stop' ? 'stopped' : 'restarted'}`, {
            unit: unit().unit.metadata.name,
          }),
        )
    } catch (e) {
      if (e instanceof ApiError && e.code === 'confirmation_cancelled') message.info(t('action.cancelled'))
      else message.error(errorMessage(e, t, te))
    } finally {
      busy.value = null
    }
  }

  return { busy, ask, alsoBoot, withDependencies, withDependents, plan, request, run }
}
