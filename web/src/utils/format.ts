// Time formatting helpers (locale aware through Intl).

export function formatTime(iso: string | undefined | null, locale = 'zh-CN'): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return ''
  return d.toLocaleString(locale, { hour12: false })
}

export function relativeTime(iso: string | undefined | null, now = Date.now(), locale = 'zh-CN'): string {
  if (!iso) return ''
  const t = new Date(iso).getTime()
  if (Number.isNaN(t) || t < 946684800000) return ''
  const diff = Math.round((t - now) / 1000)
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  const abs = Math.abs(diff)
  if (abs < 60) return rtf.format(diff, 'second')
  if (abs < 3600) return rtf.format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), 'hour')
  return rtf.format(Math.round(diff / 86400), 'day')
}

export function formatDuration(seconds: number, locale = 'zh-CN'): string {
  const s = Math.max(0, Math.round(seconds))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  const parts: string[] = []
  const nf = (n: number, unit: 'hour' | 'minute' | 'second') =>
    new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'short' }).format(n)
  if (h) parts.push(nf(h, 'hour'))
  if (m) parts.push(nf(m, 'minute'))
  if (sec || parts.length === 0) parts.push(nf(sec, 'second'))
  return parts.join(' ')
}

export function unitName(id: string): string {
  return id.split('/').pop() ?? id
}

type T = (key: string, values?: Record<string, unknown>) => string

/**
 * A span of time in the two largest units: "3 天 2 小时", "2 小时 5 分钟",
 * "5 分钟", "不到 1 分钟" (design guide section 9).
 */
export function formatSpan(seconds: number, t: T): string {
  const s = Math.max(0, Math.floor(seconds))
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  const part = (unit: 'days' | 'hours' | 'minutes', n: number) => t(`span.${unit}`, { n })
  if (d > 0) return h > 0 ? `${part('days', d)} ${part('hours', h)}` : part('days', d)
  if (h > 0) return m > 0 ? `${part('hours', h)} ${part('minutes', m)}` : part('hours', h)
  if (m > 0) return part('minutes', m)
  return t('span.lessThanMinute')
}

/**
 * A point in time: "11 月 23 日 18:17"; with the year when it is not this
 * year (design guide section 9). Empty for a missing or zero time.
 */
export function formatPoint(iso: string | undefined | null, t: T, now = Date.now()): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return t(d.getFullYear() === new Date(now).getFullYear() ? 'point.thisYear' : 'point.otherYear', {
    year: d.getFullYear(),
    month: d.getMonth() + 1,
    day: d.getDate(),
    time: `${pad(d.getHours())}:${pad(d.getMinutes())}`,
  })
}

/** Zero-padded two-digit readout: 03; larger numbers as they are. */
export function pad2(n: number): string {
  return String(n).padStart(2, '0')
}
