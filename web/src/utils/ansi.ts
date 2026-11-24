// Minimal ANSI SGR parser for log lines: 16 colours plus bright variants,
// bold, dim, italic, underline and reset. Other escape sequences are
// stripped. Produces segments rendered as spans with CSS classes.

export interface AnsiStyle {
  fg?: number
  bg?: number
  bold?: boolean
  dim?: boolean
  italic?: boolean
  underline?: boolean
}

export interface AnsiSegment {
  text: string
  style: AnsiStyle
}

// eslint-disable-next-line no-control-regex
const ESC = /\x1b\[([0-9;]*)([A-Za-z])/g

function apply(style: AnsiStyle, codes: number[]): AnsiStyle {
  let s = { ...style }
  if (codes.length === 0) codes = [0]
  for (let i = 0; i < codes.length; i++) {
    const c = codes[i] ?? 0
    if (c === 0) s = {}
    else if (c === 1) s.bold = true
    else if (c === 2) s.dim = true
    else if (c === 3) s.italic = true
    else if (c === 4) s.underline = true
    else if (c === 22) s.bold = s.dim = false
    else if (c === 23) s.italic = false
    else if (c === 24) s.underline = false
    else if (c >= 30 && c <= 37) s.fg = c - 30
    else if (c >= 90 && c <= 97) s.fg = c - 90 + 8
    else if (c === 39) delete s.fg
    else if (c >= 40 && c <= 47) s.bg = c - 40
    else if (c >= 100 && c <= 107) s.bg = c - 100 + 8
    else if (c === 49) delete s.bg
    else if ((c === 38 || c === 48) && codes[i + 1] === 5)
      i += 2 // 256 colours: ignored
    else if ((c === 38 || c === 48) && codes[i + 1] === 2) i += 4 // true colour: ignored
  }
  return s
}

export function parseAnsi(line: string): AnsiSegment[] {
  const out: AnsiSegment[] = []
  let style: AnsiStyle = {}
  let last = 0
  ESC.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = ESC.exec(line)) !== null) {
    if (m.index > last) out.push({ text: line.slice(last, m.index), style })
    if (m[2] === 'm') {
      const codes = (m[1] ?? '')
        .split(';')
        .filter((x) => x !== '')
        .map(Number)
      style = apply(style, codes)
    }
    last = ESC.lastIndex
  }
  if (last < line.length) out.push({ text: line.slice(last), style })
  return out.filter((s) => s.text !== '')
}

export function stripAnsi(line: string): string {
  return line.replace(ESC, '')
}

export function ansiClasses(s: AnsiStyle): string[] {
  const c: string[] = []
  if (s.fg !== undefined) c.push(`ansi-fg-${s.fg}`)
  if (s.bg !== undefined) c.push(`ansi-bg-${s.bg}`)
  if (s.bold) c.push('ansi-bold')
  if (s.dim) c.push('ansi-dim')
  if (s.italic) c.push('ansi-italic')
  if (s.underline) c.push('ansi-underline')
  return c
}
