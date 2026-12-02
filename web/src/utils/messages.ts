// User-visible wording for server-generated messages. The server sends a
// stable code plus params; the English message is only a fallback.
import type { FieldError, Job, JobStep } from '@/api/types'

type T = (key: string, values?: Record<string, unknown>) => string
type Te = (key: string) => boolean

/** One field error in the user's language. */
export function fieldErrorText(e: FieldError, t: T, te: Te): string {
  const code = e.code
  const p: Record<string, string> = { ...(e.params ?? {}) }
  if (!code || !te(`fieldError.${code}`)) return e.message
  if (code === 'unknown_field' && (p.suggestion || e.suggestion)) {
    return t('fieldError.unknown_field_suggest', { suggestion: p.suggestion ?? e.suggestion })
  }
  if (code === 'type' && p.expected) {
    p.expected = te(`fieldError.expected.${p.expected}`) ? t(`fieldError.expected.${p.expected}`) : p.expected
  }
  if (code === 'unknown_ref') {
    p.kind = p.kind && te(`fieldError.kind.${p.kind}`) ? t(`fieldError.kind.${p.kind}`) : (p.kind ?? '')
    if (p.known) return t('fieldError.unknown_ref_known', p)
  }
  if (code === 'required' && p.example) return t('fieldError.required_example', p)
  return t(`fieldError.${code}`, p)
}

/** The reason of a job: localised when the system gave it a code. */
export function jobReason(j: Pick<Job, 'reason' | 'reason_code' | 'reason_params'>, t: T, te: Te): string {
  const code = j.reason_code
  if (code && te(`jobs.reasonCode.${code}`)) return t(`jobs.reasonCode.${code}`, j.reason_params ?? {})
  return j.reason ?? ''
}

/** The error of a failed job: localised by code, server text as fallback. */
export function jobErrorText(j: Pick<Job, 'error'>, t: T, te: Te): string {
  const e = j.error
  if (!e) return ''
  const key = `errors.${e.code ?? 'internal'}`
  const base = te(key) ? t(key) : (e.message ?? key)
  // Refusals and unapproved jobs carry a stable reason (SPEC-0007).
  const code = e.details?.reason_code
  if (typeof code === 'string' && te(`policyReason.${code}`)) return `${base}：${t(`policyReason.${code}`)}`
  return base
}

/** Why a job step was skipped, in the user's language. */
export function skipText(
  s: Pick<JobStep, 'skip_code' | 'skip_params'>,
  t: T,
  te: Te,
  unitName: (id: string) => string = (x) => x,
): string {
  const code = s.skip_code
  if (!code) return ''
  const p: Record<string, string> = { ...(s.skip_params ?? {}) }
  if (p.unit) p.unit = unitName(p.unit)
  if (p.capability)
    p.capability = te(`capability.${p.capability}`) ? t(`capability.${p.capability}`) : p.capability
  return te(`batch.skip.${code}`) ? t(`batch.skip.${code}`, p) : code
}

/** A plan warning (a dependency left out of a start, a dependent of a stop), in the user's language. */
export function planWarningText(
  w: { code: string; unit: string; for?: string; message: string },
  t: T,
  te: Te,
  unitName: (name: string) => string = (x) => x,
): string {
  const key = `plan.warning.${w.code}`
  return te(key) ? t(key, { unit: unitName(w.unit), for: unitName(w.for ?? '') }) : w.message
}

/**
 * Why an object step (discovered.*) failed, in the user's language; other
 * steps keep their error text.
 */
export function stepErrorText(
  s: Pick<JobStep, 'error' | 'error_code' | 'error_params'>,
  t: T,
  te: Te,
): string {
  const code = s.error_code
  if (code && te(`jobs.stepError.${code}`)) return t(`jobs.stepError.${code}`, s.error_params ?? {})
  return s.error ?? ''
}

/** The observation reason of a unit's status, in the user's language. */
export function statusReasonText(
  st: { reason_code?: string; reason_params?: Record<string, string> },
  t: T,
  te: Te,
): string {
  const code = st.reason_code
  if (!code) return ''
  const cause = st.reason_params?.cause
  if (cause && te(`reason.${code}_${cause}`)) return t(`reason.${code}_${cause}`, st.reason_params ?? {})
  return te(`reason.${code}`) ? t(`reason.${code}`, st.reason_params ?? {}) : code
}

/** Why a capability is withheld, in the user's language. */
export function capabilityNoteText(
  n: { capability: string; code: string; params?: Record<string, string> },
  t: T,
  te: Te,
): string {
  return te(`capNote.${n.code}`) ? t(`capNote.${n.code}`, n.params ?? {}) : n.code
}

/** The label of an external boot setting kind ("重启策略"). */
export function bootSettingLabel(kind: string, t: T, te: Te): string {
  return te(`bootSetting.${kind}`) ? t(`bootSetting.${kind}`) : kind
}

/** The name of a job action in the user's language ("unit.stop" → 停止); the raw name only when there is none. */
export function jobActionLabel(action: string, t: T, te: Te): string {
  const key = `jobs.actions.${action.replace(/\./g, '_')}`
  return te(key) ? t(key) : action
}
