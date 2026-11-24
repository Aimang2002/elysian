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
