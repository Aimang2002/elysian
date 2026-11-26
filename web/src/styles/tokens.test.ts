// Guards the design tokens (docs/architecture/ui-design.md, section 2):
//  - tokens.css and theme.ts agree, for night, day and the system fallback;
//  - every colour token of the guide exists;
//  - no other .vue / .ts file under web/src contains a colour literal.
import { describe, expect, it } from 'vitest'

import rawCss from './tokens.css?raw'
import { palettes } from './theme'

// Prettier may write either kind of quote in selectors.
const css = rawCss.replace(/"/g, "'")

/** The custom properties declared in the block that starts at `marker`. */
function block(marker: string): Record<string, string> {
  const at = css.indexOf(marker)
  if (at < 0) throw new Error(`tokens.css has no ${marker}`)
  const open = css.indexOf('{', at)
  let depth = 0
  let end = open
  for (let i = open; i < css.length; i++) {
    if (css[i] === '{') depth++
    if (css[i] === '}' && --depth === 0) {
      end = i
      break
    }
  }
  const vars: Record<string, string> = {}
  for (const m of css.slice(open + 1, end).matchAll(/--([\w-]+)\s*:\s*([^;]+);/g)) vars[m[1]!] = m[2]!.trim()
  return vars
}

/** Compares colours ignoring case, spaces and a leading zero (`0.5` and `.5`). */
const norm = (v: string): string =>
  v
    .toLowerCase()
    .replace(/\s+/g, '')
    .replace(/\d*\.\d+/g, (n) => String(Number(n)).replace(/^0\./, '.'))

// Every colour token of the guide, section 2.2.
const guideTokens = [
  'bg',
  'card',
  'glass',
  'grid',
  'glow-a',
  'glow-b',
  'spot',
  'text',
  'text-2',
  'text-3',
  'line',
  'line-2',
  'line-strong',
  'accent',
  'accent-soft',
  'accent-line',
  'primary',
  'on-primary',
  'terminal-bg',
  'ok',
  'warn',
  'warn-soft',
  'warn-line',
  'on-warn',
  'danger',
  'danger-soft',
  'danger-line',
  'busy',
  'busy-soft',
  'muted',
  'unknown',
]

describe('design tokens', () => {
  const themes = {
    dark: block(":root[data-theme='dark']"),
    light: block(":root[data-theme='light']"),
    'light (system fallback)': block(':root:not([data-theme])'),
  } as const

  for (const [name, vars] of Object.entries(themes)) {
    const palette = palettes[name.startsWith('dark') ? 'dark' : 'light'] as Record<string, string>

    it(`tokens.css has every token of the guide in ${name}`, () => {
      for (const t of guideTokens) expect(vars, `--${t} in ${name}`).toHaveProperty(t)
    })

    it(`tokens.css and theme.ts agree in ${name}`, () => {
      for (const [key, value] of Object.entries(palette)) {
        expect(norm(vars[key] ?? '<missing>'), `--${key} in ${name}`).toBe(norm(value))
      }
      // The only token without a literal is `unknown`, an alias of --line-2.
      const extra = Object.keys(vars).filter((k) => !(k in palette))
      expect(extra).toEqual(['unknown'])
      expect(vars.unknown).toBe('var(--line-2)')
    })
  }

  it('the night palette is the default and the day palette is chosen by data-theme or the system', () => {
    expect(css).toMatch(/:root,\s*:root\[data-theme='dark'\]\s*\{/)
    expect(css).toMatch(/@media \(prefers-color-scheme: light\)\s*\{\s*:root:not\(\[data-theme\]\)/)
  })

  it('theme.ts has the same tokens for night and day', () => {
    expect(Object.keys(palettes.light).sort()).toEqual(Object.keys(palettes.dark).sort())
  })
})

// --- no colour literals outside the two token files ----------------------------

const literal = /(?<![\w&])#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3,4})\b|\b(?:rgba?|hsla?)\(/g
const allowed = new Set(['/src/styles/theme.ts', '/src/styles/tokens.test.ts', '/src/api/schema.d.ts'])
// Every .vue and .ts file of the app, as text.
const files = import.meta.glob<string>(['/src/**/*.vue', '/src/**/*.ts'], {
  query: '?raw',
  import: 'default',
  eager: true,
})

describe('colour literals', () => {
  it('appear only in styles/theme.ts (and tokens.css)', () => {
    const offenders: string[] = []
    expect(Object.keys(files).length, 'the scan found the sources').toBeGreaterThan(50)
    for (const [file, text] of Object.entries(files)) {
      if (allowed.has(file) || file.includes('/fixtures/')) continue
      for (const m of text.matchAll(literal)) {
        const line = text.slice(0, m.index).split('\n').length
        offenders.push(`${file}:${line}: ${m[0]}`)
      }
    }
    expect(offenders, 'use a token (var(--...)) instead of a colour literal').toEqual([])
  })

  it('the pattern catches what it should and nothing else', () => {
    const hits = (s: string) => [...s.matchAll(literal)].map((m) => m[0])
    expect(hits('color: #fff; background: #1A1D29; x: #12345678')).toEqual(['#fff', '#1A1D29', '#12345678'])
    expect(hits('rgba(0,0,0,.5) rgb(1,2,3) hsl(0 0% 0%)')).toEqual(['rgba(', 'rgb(', 'hsl('])
    expect(hits('href="#logs" id="#app" &#8212; var(--text)')).toEqual([])
  })
})
