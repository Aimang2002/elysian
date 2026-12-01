import { ApiError } from '@/api/http'

type T = (key: string, values?: Record<string, unknown>) => string
type Te = (key: string) => boolean

/** A user-facing message for an error, by stable code. */
export function errorMessage(e: unknown, t: T, te: Te): string {
  if (e instanceof ApiError) {
    const key = `errors.${e.code}`
    const base = te(key) ? t(key) : e.message || t('common.unknownError')
    // A policy refusal names its condition (SPEC-0007): say which.
    const code = e.details?.reason_code
    if (typeof code === 'string' && te(`policyReason.${code}`)) return `${base}：${t(`policyReason.${code}`)}`
    return e.hint && !te(key) ? `${base}（${e.hint}）` : base
  }
  return t('common.unknownError')
}
