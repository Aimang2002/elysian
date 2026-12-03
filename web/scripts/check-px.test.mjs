import { describe, expect, it } from 'vitest'

import { checkedFile, checkedName, scan } from './check-px.mjs'

describe('px check', () => {
  it('reports a px width, font size, spacing and breakpoint', () => {
    const vue = [
      '<template><div style="max-width: 460px" /></template>',
      '<style scoped>',
      '.a {',
      '  width: 120px;',
      '  font-size: 13px;',
      '  padding: 0 0.75rem 8px;',
      '  grid-template-columns: minmax(200px, 1fr) auto;',
      '}',
      '@media (max-width: 767px) {',
      '  .a { gap: 0.5rem; }',
      '}',
      '</style>',
    ].join('\n')
    expect(scan(vue).map((v) => v.line)).toEqual([1, 4, 5, 6, 7, 9])
  })

  it('reports px sizes in script: style strings, Naive UI overrides, matchMedia', () => {
    const ts = [
      "h(NTag, { style: 'margin-left:6px' })",
      "const o = { fontSizeSmall: '13px', heightMedium: '36px' }",
      "useNarrow('(max-width: 720px)')",
      ':style="{ width: \'min(520px, calc(100vw - 2rem))\' }"',
    ].join('\n')
    expect(scan(ts).map((v) => v.line)).toEqual([1, 2, 3, 4])
  })

  it('allows the listed exceptions', () => {
    const css = [
      '.a {',
      '  border: 1px solid var(--line);',
      '  border-top: 2px dashed var(--line-strong);',
      '  outline: 2px solid var(--accent);',
      '  outline-offset: -2px;',
      '  box-shadow: 0 10px 30px var(--shadow);',
      '  backdrop-filter: blur(14px) saturate(1.2);',
      '  stroke-width: 3px;',
      '  height: 1px;',
      '  margin: -1px;',
      '  bottom: calc(1rem + env(safe-area-inset-bottom, 0px));',
      '  width: 12.5rem;',
      '  transform: translate3d(${x}px, ${y}px, 0);',
      '}',
      '/* a 900px glow, 40px of travel */',
      '// below 768px the tab bar',
      ':root { --shadow-pop: 0 10px 30px black; }',
      '@media (max-width: 47.9375em) { .a { width: 4rem; } }',
    ].join('\n')
    expect(scan(css)).toEqual([])
  })

  it('checks size-like names only', () => {
    expect(checkedName('min-height')).toBe(true)
    expect(checkedName('scrollMarginTop')).toBe(true)
    expect(checkedName('--topbar-h')).toBe(true)
    expect(checkedName('border-radius')).toBe(true)
    expect(checkedName('border-top')).toBe(false)
    expect(checkedName('outline-offset')).toBe(false)
    expect(checkedName('--shadow-pop')).toBe(false)
    expect(checkedName('color')).toBe(false)
  })

  it('skips tests and the generated API types', () => {
    expect(checkedFile('src/ui/Card.vue')).toBe(true)
    expect(checkedFile('src/styles/tokens.css')).toBe(true)
    expect(checkedFile('src/utils/rem.ts')).toBe(true)
    expect(checkedFile('src/shell/Atmosphere.test.ts')).toBe(false)
    expect(checkedFile('src/api/schema.d.ts')).toBe(false)
  })
})
