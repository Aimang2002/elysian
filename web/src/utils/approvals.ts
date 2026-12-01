// Wording of approval tickets (SPEC-0007 3.2) shared by the list and the
// detail page.
import type { Approval, ApprovalState, Statement } from '@/api/types'
import type { Tone } from '@/status/present'

import { unitName } from './format'
import { jobActionLabel } from './messages'

type T = (key: string, values?: Record<string, unknown>) => string
type Te = (key: string) => boolean

/** The tone of a ticket's state: pending waits for someone, the rest is history. */
export const approvalTone: Record<ApprovalState, Tone> = {
  pending: 'warn',
  approved: 'ok',
  rejected: 'muted',
  expired: 'muted',
  invalidated: 'danger',
}

/** "停止 shigure-fe、web" — the action and its targets. */
export function approvalTitle(a: Approval, t: T, te: Te): string {
  const names = a.targets.length ? a.targets.map(unitName) : (a.objects ?? []).map((o) => o.name)
  const shown = names.slice(0, 3).join(t('approvals.listSep'))
  const more = names.length > 3 ? t('approvals.andMore', { n: names.length }) : ''
  return `${jobActionLabel(a.action, t, te)} ${shown}${more}`
}

/** Who asked: name and kind:id. */
export function requesterLabel(a: Approval): string {
  const p = a.principal
  const id = `${p.kind}:${p.id}`
  return p.name ? `${p.name}（${id}）` : id
}

/** Why a ticket ended the way it did (result_code), localised. */
export function approvalResult(a: Approval, t: T, te: Te): string {
  const code = a.result_code
  if (!code) return ''
  return te(`policyReason.${code}`) ? t(`policyReason.${code}`) : code
}

/** A statement's resource scope in words. */
export function resourcesText(s: Statement, t: T): string {
  const r = s.resources
  const sep = t('approvals.listSep')
  if (r.all) return t('approvals.resources.all')
  if (r.providers?.length) return t('approvals.resources.providers', { list: r.providers.join(sep) })
  return t('approvals.resources.units', { list: (r.units ?? []).join(sep) })
}

/** A statement's conditions in words, one per entry. */
export function conditionsText(s: Statement, t: T): string[] {
  const c = s.conditions
  if (!c) return []
  const out: string[] = []
  const sep = t('approvals.listSep')
  if (c.max_per_hour) out.push(t('approvals.conditions.max_per_hour', { n: c.max_per_hour }))
  if (c.cooldown_per_unit) out.push(t('approvals.conditions.cooldown_per_unit', { d: c.cooldown_per_unit }))
  if (c.max_units_per_job) out.push(t('approvals.conditions.max_units_per_job', { n: c.max_units_per_job }))
  if (c.time_window) {
    const days = c.time_window.days?.length
      ? t('approvals.conditions.days', {
          list: c.time_window.days.map((d) => t(`approvals.weekday.${d}`)).join(sep),
        })
      : ''
    out.push(t('approvals.conditions.time_window', { from: c.time_window.from, to: c.time_window.to, days }))
  }
  if (c.source_ips?.length) out.push(t('approvals.conditions.source_ips', { list: c.source_ips.join(sep) }))
  if (c.require_plan) out.push(t('approvals.conditions.require_plan'))
  return out
}
