// Helpers for the x-ops-* annotated JSON Schemas served by the backend
// (vocabulary: docs/guides/development.md). Nothing here knows provider
// kinds; behaviour comes from the schema only.
import type { JsonSchema } from '@/api/types'

export type Widget = 'args' | 'kv' | 'duration' | 'unit-ref' | 'group-ref' | 'tags' | 'tri-state'

export interface Ann {
  order?: number
  widget?: Widget
  immutable?: boolean
  /** Only an admin may set it (x-ops-admin-only); read-only for everyone else. */
  adminOnly?: boolean
  hidden?: boolean
  advanced?: boolean
  optionalSection?: boolean
  effect?: 'restart' | 'immediate'
  notice?: string
  placeholder?: string
  enumLabels?: Record<string, string>
  when?: Record<string, unknown[]>
}

export function ann(s: JsonSchema): Ann {
  return {
    order: typeof s['x-ops-order'] === 'number' ? s['x-ops-order'] : undefined,
    widget: s['x-ops-widget'] as Widget | undefined,
    immutable: s['x-ops-immutable'] === true,
    adminOnly: s['x-ops-admin-only'] === true,
    hidden: s['x-ops-hidden'] === true,
    advanced: s['x-ops-advanced'] === true,
    optionalSection: s['x-ops-optional-section'] === true,
    effect: s['x-ops-effect'] as Ann['effect'],
    notice: typeof s['x-ops-notice'] === 'string' ? s['x-ops-notice'] : undefined,
    placeholder: typeof s['x-ops-placeholder'] === 'string' ? s['x-ops-placeholder'] : undefined,
    enumLabels: s['x-ops-enum-labels'] as Record<string, string> | undefined,
    when: s['x-ops-when'] as Record<string, unknown[]> | undefined,
  }
}

export function props(s: JsonSchema): [string, JsonSchema][] {
  const p = (s.properties ?? {}) as Record<string, JsonSchema>
  return Object.entries(p)
    .map(([k, v], i) => ({ k, v, o: ann(v).order ?? 1000 + i }))
    .sort((a, b) => a.o - b.o)
    .map(({ k, v }) => [k, v])
}

export function schemaType(s: JsonSchema): string {
  const t = s.type
  return Array.isArray(t) ? String(t[0]) : String(t ?? (s.properties ? 'object' : 'string'))
}

/** Whether a field is shown given the value of its parent object. */
export function visible(s: JsonSchema, parent: unknown): boolean {
  const a = ann(s)
  if (a.hidden) return false
  if (!a.when) return true
  const obj = (parent ?? {}) as Record<string, unknown>
  return Object.entries(a.when).every(([k, allowed]) => allowed.includes(obj[k]))
}

/**
 * Merges a provider's schema (whose properties are keys of `spec`) into
 * the generic unit schema, after the generic spec fields.
 */
export function mergeProviderSchema(unit: JsonSchema, provider: JsonSchema | undefined): JsonSchema {
  const merged = JSON.parse(JSON.stringify(unit)) as JsonSchema
  const specProps = (((merged.properties as Record<string, JsonSchema>)?.spec ?? {}).properties ??
    {}) as Record<string, JsonSchema>
  if (provider) {
    let n = 0
    for (const [k, v] of Object.entries((provider.properties ?? {}) as Record<string, JsonSchema>)) {
      specProps[k] = { ...v, 'x-ops-order': (ann(v).order ?? 0) + 500 + n++ }
    }
  }
  return merged
}

/** True when any field below the schema node is restart-effect. */
export function effectOf(s: JsonSchema, inherited?: Ann['effect']): Ann['effect'] {
  return ann(s).effect ?? inherited
}
