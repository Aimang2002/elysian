import type { InjectionKey, Ref } from 'vue'

import type { Path } from './doc'

/** Shared state of one schema-driven form. */
export interface FormContext {
  /** Creating a new unit (x-ops-immutable fields are editable). */
  creating: Ref<boolean>
  /** The session's user is an admin (x-ops-admin-only fields are editable). */
  admin: Ref<boolean>
  /** Field errors from the last preflight, by dotted path. */
  errors: Ref<Record<string, string>>
  /** Names of existing units (unit-ref widget). */
  units: Ref<string[]>
  /** Known group names (group-ref widget). */
  groups: Ref<string[]>
  /** Example values by dotted path (from the chosen template), shown as input hints. */
  hints: Ref<Record<string, string>>
  /** Paths of fields that are rendered (to list unclaimed errors). */
  claim: (path: Path) => void
  update: (path: Path, value: unknown) => void
}

export const formKey: InjectionKey<FormContext> = Symbol('opsForm')
