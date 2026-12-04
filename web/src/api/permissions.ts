// The permission vocabulary (ADR-0014 section 1) and the preset templates
// (section 4), for the token form. The server is the authority: the lists
// here are checked against it (internal/api TestFrontendPermissions) and
// against api/openapi.yaml (permissions.test.ts), so a change on either
// side fails a test instead of showing a wrong form.
import type { PermissionName } from './types'

/** The vocabulary in display order; the same order as the server's. */
export const PERMISSIONS: readonly PermissionName[] = [
  'units:read',
  'logs:read',
  'units:control',
  'units:stop',
  'units:edit',
  'units:delete',
  'inbox:manage',
  'groups:write',
  'access_path:close',
  'jobs:read',
  'boots:read',
  'alerts:read',
  'alerts:ack',
  'alerts:rules',
  'audit:read',
  'tokens:manage',
  'policy:manage',
  'automation:resume',
  'approvals:decide',
  'automation:pause',
  'agents:manage',
  'host:read',
  'units:exec',
  'notify:manage',
]

/** The forbidden zone: no token or agent may hold these (ADR-0014 section 1). */
export const FORBIDDEN: readonly PermissionName[] = [
  'tokens:manage',
  'policy:manage',
  'automation:resume',
  'approvals:decide',
  'agents:manage',
  'units:exec',
  'notify:manage',
]

/**
 * The preset templates: the starting points of a token (ADR-0014 section 4).
 * The admin template holds everything outside the forbidden zone.
 */
export const TEMPLATES = {
  read: ['units:read', 'logs:read', 'jobs:read', 'boots:read', 'alerts:read', 'audit:read', 'host:read'],
  operate: [
    'units:read',
    'logs:read',
    'jobs:read',
    'boots:read',
    'alerts:read',
    'audit:read',
    'host:read',
    'units:control',
    'units:stop',
    'groups:write',
    'alerts:ack',
  ],
  admin: [
    'units:read',
    'logs:read',
    'units:control',
    'units:stop',
    'units:edit',
    'units:delete',
    'inbox:manage',
    'groups:write',
    'access_path:close',
    'jobs:read',
    'boots:read',
    'alerts:read',
    'alerts:ack',
    'alerts:rules',
    'audit:read',
    'automation:pause',
    'host:read',
  ],
} as const satisfies Record<string, readonly PermissionName[]>

export type TemplateName = keyof typeof TEMPLATES

/** The template names in the order the form shows them. */
export const TEMPLATE_NAMES: readonly TemplateName[] = ['read', 'operate', 'admin']

/** The permissions of a template as a list. */
export function templatePermissions(name: TemplateName): PermissionName[] {
  return [...TEMPLATES[name]]
}

/** Whether p belongs to the forbidden zone. */
export function isForbidden(p: PermissionName): boolean {
  return FORBIDDEN.includes(p)
}
