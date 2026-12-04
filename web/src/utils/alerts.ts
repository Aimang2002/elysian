// Display helpers of the alert center: what an alert is about, how long it
// lasted, which tone its severity has. Shared by the list, the detail page
// and the overview markers.
import type { Alert, Severity, UnitView } from '@/api/types'
import type { Tone } from '@/status/present'

type T = (key: string, values?: Record<string, unknown>) => string

/** The tone of a severity: critical red, warning amber, info muted. */
export function severityTone(s: Severity | string): Tone {
  if (s === 'critical') return 'danger'
  if (s === 'warning') return 'warn'
  return 'muted'
}

export const severityOrder: readonly Severity[] = ['critical', 'warning', 'info']

/** What the alert is about: the unit's title, "来源 docker", the disk path. */
export function alertTarget(a: Alert, units: Record<string, UnitView | undefined>, t: T): string {
  if (a.unit) {
    const u = units[a.unit]
    return u?.unit.metadata.title || u?.unit.metadata.name || a.unit.split('/').pop() || a.unit
  }
  switch (a.rule) {
    case 'provider_unavailable':
      return t('alerts.target.provider', { name: a.target })
    case 'boot_not_ready':
      return t('alerts.target.boot', { id: a.target.slice(0, 8) })
    case 'manager_restarted':
      return t('alerts.target.manager')
    case 'disk_usage':
      return t('alerts.target.disk', { path: a.target })
    case 'data_disk_low':
      return t('alerts.target.dataDisk', { path: a.target })
    case 'host_memory_low':
      return t('alerts.target.memory')
    case 'host_cpu_saturated':
      return t('alerts.target.cpu')
    case 'power_on_battery':
      return t('alerts.target.power')
    case 'gpu_overheat':
      return t('alerts.target.gpu', { id: a.target })
  }
  return a.target
}

/** Seconds from the first sighting to the resolution (or now). */
export function alertSeconds(a: Alert, now: number): number {
  const start = new Date(a.starts_at).getTime()
  const end = a.resolved_at ? new Date(a.resolved_at).getTime() : now
  return Math.max(0, (end - start) / 1000)
}

/** The rule's name, translated when known. */
export function ruleLabel(rule: string, t: T, te: (key: string) => boolean): string {
  return te(`alerts.rule.${rule}`) ? t(`alerts.rule.${rule}`) : rule
}
