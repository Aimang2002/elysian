import { describe, expect, it } from 'vitest'

import { ansiClasses, parseAnsi, stripAnsi } from './ansi'
import { highlightLine, toYaml } from './yaml'

describe('ansi', () => {
  it('parses colours, bold and reset', () => {
    const segs = parseAnsi('plain \x1b[1;31mred bold\x1b[0m done \x1b[92mbright\x1b[39m')
    expect(segs.map((s) => s.text)).toEqual(['plain ', 'red bold', ' done ', 'bright'])
    expect(ansiClasses(segs[1]!.style)).toEqual(['ansi-fg-1', 'ansi-bold'])
    expect(segs[2]!.style).toEqual({})
    expect(ansiClasses(segs[3]!.style)).toEqual(['ansi-fg-10'])
    expect(stripAnsi('\x1b[2Ka\x1b[33mb')).toBe('ab')
  })
})

describe('yaml', () => {
  it('emits readable YAML and quotes ambiguous strings', () => {
    const out = toYaml({ a: 1, b: 'yes', c: ['x', '1'], d: { e: true, f: [] }, g: [{ h: 'i', j: 2 }] })
    expect(out).toBe('a: 1\nb: "yes"\nc:\n  - x\n  - "1"\nd:\n  e: true\n  f: []\ng:\n  - h: i\n    j: 2\n')
    expect(highlightLine('  port: 8080').map((t) => t.kind)).toEqual(['text', 'key', 'punct', 'number'])
  })
})
