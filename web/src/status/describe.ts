// One line of explanation for a unit, in the user's language: why it needs
// attention, or the short facts under a quiet row on the overview.
import type { UnitView } from '@/api/types'
import { formatSpan } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'

import { present } from './present'

type T = (key: string, values?: Record<string, unknown>) => string
type Te = (key: string) => boolean

function flappingText(s: UnitView['status'], t: T): string {
  const base = t('describe.flapping', {
    minutes: Math.max(1, Math.round((s.restart_window_seconds ?? 600) / 60)),
    count: s.recent_restarts ?? 0,
  })
  const code = s.exit?.reason === 'exited' ? s.exit.code : null
  return code === null || code === undefined ? base : base + t('describe.lastExit', { code })
}

/**
 * Why the unit is shown as it is: for attention items the cause (a
 * localised reason code, restart counts, the missing container); empty
 * when there is nothing to add.
 */
export function describeUnit(
  u: Pick<UnitView, 'status'> & Partial<Pick<UnitView, 'unit'>>,
  t: T,
  te: Te,
): string {
  const p = present(u)
  const reason = statusReasonText(u.status, t, te)
  switch (p.key) {
    case 'flapping':
      return flappingText(u.status, t)
    case 'should_stop':
      return t('present.hint.should_stop')
    case 'unhealthy':
      return t('describe.unhealthy')
    case 'should_run':
      return reason || t('describe.shouldRun', { phase: t(`phase.${u.status.phase}`) })
    case 'reason':
    case 'unknown':
      return reason
    case 'waiting':
      return t('describe.waiting', { unit: u.status.waiting_for ?? '' })
    default:
      return ''
  }
}

/**
 * The short facts under a row's title (design guide 6.2): the cause for
 * rows that need attention, how long a running unit has been up, otherwise
 * what it is doing.
 */
export function rowMeta(u: UnitView, now: number, t: T, te: Te): string {
  const p = present(u)
  if (p.group === 'attention' || p.key === 'waiting') return describeUnit(u, t, te)
  // A source that cannot be asked is explained once, by the overview's verdict, not on every row.
  if (p.group === 'unknown') return ''
  const s = u.status
  if (s.phase === 'running' && s.started_at) {
    const since = Date.parse(s.started_at)
    if (!Number.isNaN(since) && since > 946684800000) {
      const up = t('describe.uptime', { span: formatSpan((now - since) / 1000, t) })
      return s.health === 'healthy' ? `${t('health.healthy')} · ${up}` : up
    }
  }
  if (p.key === 'held') return t('describe.held')
  if (p.key === 'disabled') return t('describe.disabled')
  if (p.key === 'completed') return t('present.label.completed')
  return t(`phase.${s.phase}`)
}
