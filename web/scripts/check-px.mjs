// Pixel check (SPEC-0010 section 2.1, docs/architecture/ui-design.md
// section 2.6): sizes in web/src are relative. Fails when a width, height,
// font size, spacing, radius or position is written in px, or when a media
// query or matchMedia string uses a px breakpoint.
//
// Allowed exceptions (and why):
// - 0-2px values anywhere: hairlines and one-pixel nudges stay crisp on
//   high-density screens; in rem they can blur or vanish.
// - Properties that are not sizes of the layout: borders (except
//   border-radius), outlines and outline-offset (focus rings), box-shadow and
//   text-shadow offsets (and the --shadow-* tokens), filter and
//   backdrop-filter blur radii, SVG stroke widths, text decoration.
// - Test files (*.test.ts) assert what the browser renders, in px, and the
//   generated API types (src/api/schema.d.ts) are not ours.
// - Comments.
// Pointer coordinates and canvas sizes computed in script (`${x}px`) are not
// literals and are not checked.
//
// Usage: node scripts/check-px.mjs [dir] (default: src). `pnpm check:px`.
import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

/** Declarations whose px values are never a layout size. */
const EXEMPT_PROP =
  /^(?:-webkit-)?(?:border(?!.*radius).*|outline.*|box-shadow|text-shadow|filter|backdrop-filter|stroke.*|--shadow.*|text-decoration.*|text-underline-offset)$/

/** Names (kebab-case) that are sizes: one of these words as a whole segment. */
const SIZE_WORD =
  /(?:^|-)(?:width|height|size|padding|margin|gap|radius|top|right|bottom|left|inset|basis|flex|columns|rows|spacing|indent|translate|transform|offset|font)(?:-|$)/

const PX = /(-?\d+(?:\.\d+)?)px\b/g
// name: value — in CSS (values may run over lines) and in script (quoted
// values). The value is a lookahead, so `style: 'margin-left:6px'` also
// yields its inner declaration.
const DECL = /(?<![\w$-])(--[\w-]+|-?[a-zA-Z][\w-]*)\s*:\s*['"`]?(?=([^;{}'"`]*))/g
const MEDIA_PX = /@media[^{]*?\d+(?:\.\d+)?px/g

const kebab = (s) => s.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)

function stripComments(text) {
  // Keep line breaks so reported line numbers stay right.
  const blank = (m) => m.replace(/[^\n]/g, ' ')
  return text
    .replace(/\/\*[\s\S]*?\*\//g, blank)
    .replace(/<!--[\s\S]*?-->/g, blank)
    .replace(/(^|[\s;{}(,])\/\/[^\n]*/g, (m, lead) => lead + blank(m.slice(lead.length)))
}

/** Is a declaration name one whose px values are checked? */
export function checkedName(name) {
  const n = kebab(name)
  if (EXEMPT_PROP.test(n)) return false
  if (n.startsWith('--')) return true
  return SIZE_WORD.test(n.replace(/^-webkit-/, ''))
}

/**
 * The px violations in one source text.
 * @param {string} text
 * @returns {{ line: number, text: string }[]}
 */
export function scan(text) {
  const src = stripComments(text)
  const found = []
  const lineOf = (i) => src.slice(0, i).split('\n').length
  // One report per line.
  const report = (i, what) => {
    const line = lineOf(i)
    if (!found.some((f) => f.line === line)) found.push({ line, text: what.trim() })
  }
  for (const m of src.matchAll(MEDIA_PX)) report(m.index, m[0])
  for (const m of src.matchAll(DECL)) {
    const [, name, value] = m
    if (!checkedName(name)) continue
    for (const p of value.matchAll(PX)) {
      if (Math.abs(Number(p[1])) > 2) {
        report(m.index, `${name}: ${value}`)
        break
      }
    }
  }
  // A media query string in script: '(max-width: 767px)'.
  for (const m of src.matchAll(/\((?:min|max)-(?:width|height):\s*\d+(?:\.\d+)?px\)/g)) report(m.index, m[0])
  return found.sort((a, b) => a.line - b.line)
}

/** Files that are checked: .vue, .css and .ts, except tests and generated types. */
export function checkedFile(path) {
  return /\.(vue|css|ts)$/.test(path) && !/\.test\.ts$/.test(path) && !path.endsWith('api/schema.d.ts')
}

function walk(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)],
  )
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const root = fileURLToPath(new URL('..', import.meta.url))
  const dir = join(root, process.argv[2] ?? 'src')
  let n = 0
  for (const file of walk(dir).filter(checkedFile)) {
    for (const v of scan(readFileSync(file, 'utf8'))) {
      console.error(`${relative(root, file)}:${v.line}: px size: ${v.text}`)
      n++
    }
  }
  if (n) {
    console.error(
      `\n${n} px size(s): use the rem tokens in src/styles/tokens.css or a relative unit (rem, em, %, fr, vw, vh, min/max/clamp); see docs/architecture/ui-design.md section 2.6`,
    )
    process.exit(1)
  }
  console.log('no px sizes in web/src')
}
