import type { FieldError } from '@/api/types'

/**
 * Maps API field errors to form paths ("spec.process.command"), with the
 * text produced by `text` (the localised message; see utils/messages).
 */
export function fieldErrorMap(
  errors: FieldError[] | undefined,
  text: (e: FieldError) => string = (e) => e.message,
): Record<string, string> {
  const out: Record<string, string> = {}
  for (const e of errors ?? []) {
    const key = e.field ?? ''
    const msg = text(e)
    out[key] = out[key] ? `${out[key]}；${msg}` : msg
  }
  return out
}

/**
 * The error shown under a field: its own, or errors of its items
 * ("spec.process.command.0" shows under "spec.process.command"), or of
 * unknown keys directly under it when it is a section.
 */
export function errorFor(map: Record<string, string>, key: string, leaf: boolean): string | undefined {
  if (map[key]) return map[key]
  if (!leaf) return undefined
  const prefix = key + '.'
  const sub = Object.entries(map).filter(([k]) => k.startsWith(prefix))
  return sub.length ? sub.map(([, m]) => m).join('; ') : undefined
}

/** Errors whose field no shown input claims (for a summary list). */
export function unclaimed(map: Record<string, string>, claimed: Set<string>): [string, string][] {
  return Object.entries(map).filter(([k]) => ![...claimed].some((c) => k === c || k.startsWith(c + '.')))
}
