// Starting, stopping and restarting a unit from a button: the confirmation
// rules and the result messages, shared by every place that offers these
// buttons (the unit's own page, the list, the overview's attention rows).
// Stop always asks first ("also turn off start-on-boot"); starting a unit
// that does not start on boot offers "also turn it on". What a button may
// do is decided by the caller from the unit's capabilities.
import { useMessage } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { ApiError } from '@/api/http'
import type { UnitAction, UnitView } from '@/api/types'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'

export function useUnitActions(unit: () => UnitView) {
  const store = useUnitsStore()
  const message = useMessage()
  const { t, te } = useI18n()
  const busy = ref<UnitAction | null>(null)
  const ask = ref<'start' | 'stop' | null>(null)
  const alsoBoot = ref(false)
  const enabled = computed(() => unit().unit.spec.enabled === true)

  /** A button was clicked: run now, or open the confirmation first. */
  function request(action: UnitAction): void {
    if (action === 'stop' || (action === 'start' && !enabled.value)) {
      alsoBoot.value = false
      ask.value = action as 'start' | 'stop'
      return
    }
    void run(action, false)
  }

  async function run(action: UnitAction, setBoot: boolean): Promise<void> {
    ask.value = null
    busy.value = action
    try {
      await store.act(unit().id, action, { setBoot })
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

  return { busy, ask, alsoBoot, request, run }
}
