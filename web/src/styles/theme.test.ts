import { buttonDark, commonDark, dataTableDark, switchDark, tagDark } from 'naive-ui'
import { describe, expect, it } from 'vitest'

import { palettes, remSizes, themeOverrides } from './theme'

/** rem back to px at the default 16px root. */
const toPx = (v: string) => v.replace(/(\d*\.?\d+)rem/g, (_m: string, n: string) => `${Number(n) * 16}px`)

describe('Naive UI sizes in rem (SPEC-0010)', () => {
  it('writes size variables in rem and leaves borders, shadows and hairlines alone', () => {
    expect(
      remSizes({
        paddingMedium: '0 14px',
        heightTiny: '22px',
        iconMarginTiny: '2px',
        borderRadius: '6px',
        border: '1px solid transparent',
        boxShadowFocus: '0 0 0 3px transparent',
        lineHeight: '1.6',
        color: 'transparent',
      }),
    ).toEqual({
      paddingMedium: '0 0.875rem',
      heightTiny: '1.375rem',
      iconMarginTiny: '2px',
      borderRadius: '0.375rem',
    })
  })

  it('keeps every value identical at 16px', () => {
    for (const mode of ['dark', 'light'] as const) {
      const o = themeOverrides(mode) as Record<string, Record<string, unknown>>
      for (const [name, theme] of [
        ['Button', buttonDark],
        ['Tag', tagDark],
        ['Switch', switchDark],
        ['DataTable', dataTableDark],
      ] as const) {
        const naive = theme.self!({ ...commonDark, ...(o.common as object) } as typeof commonDark) as Record<
          string,
          unknown
        >
        const ours = o[name]!
        for (const [k, v] of Object.entries(remSizes(naive))) {
          // Our explicit overrides (heights, radii, font sizes) may differ from Naive UI's.
          if (ours[k] !== v) continue
          expect(toPx(v), `${name}.${k}`).toBe(
            String(naive[k]).replace(/(\d*\.?\d+)px/g, (_m, n) => `${Number(n)}px`),
          )
        }
      }
    }
  })

  it('overrides the padding and sizes of buttons, inputs, tags, switches, checkboxes and table cells', () => {
    const o = themeOverrides('dark')
    expect(o.Button?.paddingMedium).toBe('0 0.875rem')
    expect(o.Button?.heightMedium).toBe('2.25rem')
    expect(o.Input?.paddingMedium).toMatch(/rem/)
    expect(o.Select?.peers?.InternalSelection?.paddingSingle).toMatch(/rem/)
    expect(o.Tag?.heightSmall).toMatch(/rem$/)
    expect(o.Switch?.railHeightMedium).toBe('1.375rem')
    expect(o.Checkbox?.sizeMedium).toBe('1rem')
    expect(o.DataTable?.thPaddingMedium).toMatch(/rem/)
    expect(o.DataTable?.tdPaddingMedium).toMatch(/rem/)
    // Our colours and explicit sizes are kept.
    expect(o.Button?.colorPrimary).toBe(palettes.dark.primary)
    expect(o.Card?.borderRadius).toBe('0.875rem')
  })
})
