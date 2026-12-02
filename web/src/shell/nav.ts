// The navigation of the shell (design guide section 4). Codes are fixed:
// a new page is appended with the next code, nothing is renumbered.
export type NavName =
  | 'overview'
  | 'units'
  | 'inbox'
  | 'jobs'
  | 'boots'
  | 'settings'
  | 'alerts'
  | 'approvals'
  | 'audit'
  | 'resources'

export interface NavItem {
  name: NavName
  /** Two-digit code shown before the name. */
  code: string
  /** Route names that belong to this entry (a unit's page belongs to "units"). */
  routes: readonly string[]
}

export interface NavGroup {
  /** i18n key suffix: nav.group.<group>. */
  group: 'overview' | 'records' | 'system'
  items: readonly NavItem[]
}

export const navGroups: readonly NavGroup[] = [
  {
    group: 'overview',
    items: [
      { name: 'overview', code: '01', routes: ['overview'] },
      { name: 'units', code: '02', routes: ['units', 'unit', 'unit-new', 'unit-edit'] },
      { name: 'inbox', code: '03', routes: ['inbox'] },
      // M4: appended with the next code; it sits with what needs watching.
      { name: 'alerts', code: '07', routes: ['alerts', 'alert'] },
      // M5: what waits for a person's decision sits with what needs watching.
      { name: 'approvals', code: '08', routes: ['approvals', 'approval'] },
      // SPEC-0008: the machine itself, with what is watched.
      { name: 'resources', code: '10', routes: ['resources'] },
    ],
  },
  {
    group: 'records',
    items: [
      { name: 'jobs', code: '04', routes: ['jobs', 'job'] },
      { name: 'boots', code: '05', routes: ['boots', 'boot'] },
      // M5 batch 2: the audit log, filtered by principal chain.
      { name: 'audit', code: '09', routes: ['audit'] },
    ],
  },
  { group: 'system', items: [{ name: 'settings', code: '06', routes: ['settings'] }] },
]

export const navItems: readonly NavItem[] = navGroups.flatMap((g) => g.items)

/** The nav entry of a route: by route name, so "/" is not active on every page. */
export function navOf(routeName: unknown): NavName | null {
  const name = String(routeName ?? '')
  return navItems.find((n) => n.routes.includes(name))?.name ?? null
}

/** The phone tab bar: the entries that fit, then "more" for the rest. */
export const tabNames: readonly NavName[] = ['overview', 'units', 'jobs']
/** Entries inside the "more" sheet (the account is added by the sheet itself). */
export const moreNames: readonly NavName[] = [
  'inbox',
  'alerts',
  'approvals',
  'resources',
  'boots',
  'audit',
  'settings',
]

/** The nav group of a page: where its crumb starts. */
export function groupOf(name: NavName): NavGroup['group'] {
  return navGroups.find((g) => g.items.some((i) => i.name === name))!.group
}

/** The crumb of a page (design guide 4): its nav group and its own name, "概览 / 服务". */
export function navCrumb(t: (key: string) => string, name: NavName, own?: string): string {
  return `${t(`nav.group.${groupOf(name)}`)} / ${own ?? t(`nav.${name}`)}`
}
