// A small YAML emitter and highlighter for showing unit specs read-only.
// It only needs to handle JSON values (objects, arrays, scalars).

function scalar(v: unknown): string {
  if (v === null || v === undefined) return 'null'
  if (typeof v === 'number' || typeof v === 'boolean') return String(v)
  const s = String(v)
  if (
    s === '' ||
    /^[\s]|[\s]$/.test(s) ||
    /[:#\n{}[\],&*!|>'"%@`]/.test(s) ||
    /^(true|false|null|yes|no|on|off|~)$/i.test(s) ||
    /^[-+]?(\d|\.\d)/.test(s) ||
    s.startsWith('- ')
  ) {
    return JSON.stringify(s)
  }
  return s
}

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function emit(v: unknown, indent: number, out: string[]): void {
  const pad = '  '.repeat(indent)
  if (isObject(v)) {
    for (const [k, val] of Object.entries(v)) {
      if (val === undefined) continue
      if ((isObject(val) && Object.keys(val).length) || (Array.isArray(val) && val.length)) {
        out.push(`${pad}${k}:`)
        emit(val, indent + 1, out)
      } else if (isObject(val)) {
        out.push(`${pad}${k}: {}`)
      } else if (Array.isArray(val)) {
        out.push(`${pad}${k}: []`)
      } else {
        out.push(`${pad}${k}: ${scalar(val)}`)
      }
    }
  } else if (Array.isArray(v)) {
    for (const item of v) {
      if (isObject(item) && Object.keys(item).length) {
        const lines: string[] = []
        emit(item, indent + 1, lines)
        const first = lines[0] ?? ''
        out.push(`${pad}- ${first.trimStart()}`, ...lines.slice(1))
      } else if (Array.isArray(item)) {
        out.push(`${pad}- ${JSON.stringify(item)}`)
      } else {
        out.push(`${pad}- ${scalar(item)}`)
      }
    }
  } else {
    out.push(pad + scalar(v))
  }
}

export function toYaml(v: unknown): string {
  const out: string[] = []
  emit(v, 0, out)
  return out.join('\n') + '\n'
}

export type YamlTokenKind = 'key' | 'string' | 'number' | 'bool' | 'punct' | 'comment' | 'text'

export interface YamlToken {
  kind: YamlTokenKind
  text: string
}

/** Tokenizes one emitted line for highlighting. */
export function highlightLine(line: string): YamlToken[] {
  const out: YamlToken[] = []
  const m = /^(\s*)(- )?([^:\s][^:]*?)(:)(\s|$)(.*)$/.exec(line)
  let rest: string
  if (m) {
    out.push({ kind: 'text', text: (m[1] ?? '') + (m[2] ?? '') })
    out.push({ kind: 'key', text: m[3] ?? '' })
    out.push({ kind: 'punct', text: (m[4] ?? '') + (m[5] ?? '') })
    rest = m[6] ?? ''
  } else {
    const lead = /^(\s*)(- )?/.exec(line)
    const l = lead?.[0] ?? ''
    out.push({ kind: 'text', text: l })
    rest = line.slice(l.length)
  }
  if (rest === '') return out.filter((t) => t.text !== '')
  let kind: YamlTokenKind
  if (/^".*"$/.test(rest)) kind = 'string'
  else if (/^[-+]?\d+(\.\d+)?$/.test(rest)) kind = 'number'
  else if (/^(true|false|null)$/.test(rest)) kind = 'bool'
  else if (/^\[.*\]$|^\{\}$/.test(rest)) kind = 'punct'
  else kind = 'string'
  out.push({ kind, text: rest })
  return out.filter((t) => t.text !== '')
}
