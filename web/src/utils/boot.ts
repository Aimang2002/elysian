// Shared views of boot sessions (overview line, records pages).
import type { BootSession, BootUnit } from '@/api/types'

type T = (key: string, values?: Record<string, unknown>) => string
type Te = (key: string) => boolean

/** Why a unit is not ready after a boot, in the user's language. */
export function bootReasonText(u: BootUnit, t: T, te: Te): string {
  const code = u.reason_code
  if (!code) return ''
  const p: Record<string, string> = { ...(u.reason_params ?? {}) }
  if (p.phase && te(`phase.${p.phase}`)) p.phase = t(`phase.${p.phase}`)
  if (p.health && te(`health.${p.health}`)) p.health = t(`health.${p.health}`)
  // start_failed: the same causes as unit status, never the raw error.
  if (code === 'start_failed' && p.cause && te(`reason.start_failed_${p.cause}`))
    return t(`reason.start_failed_${p.cause}`, p)
  return te(`bootRec.reason.${code}`) ? t(`bootRec.reason.${code}`, p) : code
}

/** Units of a session, not-ready first, then by start time. */
export function orderedBootUnits(b: BootSession): BootUnit[] {
  const rank = (u: BootUnit) => (u.outcome === 'failed' ? 0 : u.outcome === 'pending' ? 1 : 2)
  return [...(b.units ?? [])].sort(
    (a, c) =>
      rank(a) - rank(c) ||
      (a.started_at ?? '').localeCompare(c.started_at ?? '') ||
      a.unit.localeCompare(c.unit),
  )
}

/** Seconds from the boot to a time, or null. */
export function offsetSeconds(b: BootSession, at?: string): number | null {
  if (!at) return null
  return Math.max(0, (new Date(at).getTime() - new Date(b.started_at).getTime()) / 1000)
}
