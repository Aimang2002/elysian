// Naive UI theme overrides generated from the design tokens, night and day
// (docs/architecture/ui-design.md, section 2). The values here repeat the
// ones in tokens.css, because Naive UI computes derived colours from real
// colour strings and cannot take CSS variables; styles/tokens.test.ts fails
// when the two drift apart. This file and tokens.css are the only places
// where colour literals are allowed.
import {
  buttonDark,
  checkboxDark,
  commonDark,
  commonLight,
  dataTableDark,
  inputDark,
  internalSelectionDark,
  radioDark,
  switchDark,
  tagDark,
  type GlobalThemeOverrides,
  type ThemeCommonVars,
} from 'naive-ui'

export type ThemeMode = 'dark' | 'light'

/** One value per token and theme; keys are the CSS variable names without `--`. */
export const palettes = {
  dark: {
    bg: '#0F1118',
    card: 'rgba(24,27,38,.86)',
    glass: 'rgba(20,23,33,.72)',
    pop: '#1A1D29',
    hover: 'rgba(205,210,255,.06)',
    grid: 'rgba(205,210,255,.05)',
    'glow-a': 'rgba(196,150,186,.20)',
    'glow-b': 'rgba(214,182,128,.09)',
    spot: 'rgba(206,168,196,.12)',
    'seal-a': '#D4A5C8',
    'seal-b': '#D6B680',
    text: '#E8EAF3',
    'text-2': '#A9AEC3',
    'text-3': '#8C92A9',
    line: 'rgba(205,210,255,.08)',
    'line-2': 'rgba(205,210,255,.14)',
    'line-strong': '#5E6582',
    accent: '#A396FF',
    'accent-soft': 'rgba(163,150,255,.13)',
    'accent-line': 'rgba(163,150,255,.45)',
    primary: '#E8EAF3',
    'on-primary': '#0F1118',
    'terminal-bg': '#0B0D13',
    'terminal-text': '#D9DCE8',
    'terminal-dim': '#6E7590',
    'ansi-0': '#4B5266',
    'ansi-1': '#F47174',
    'ansi-2': '#4ADE80',
    'ansi-3': '#F2C46D',
    'ansi-4': '#7CB4FF',
    'ansi-5': '#C792EA',
    'ansi-6': '#5BD1D7',
    'ansi-7': '#D9DCE8',
    'ansi-8': '#6E7590',
    'ansi-9': '#FF8F9B',
    'ansi-10': '#86EFAC',
    'ansi-11': '#F9D98A',
    'ansi-12': '#A5CBFF',
    'ansi-13': '#DDB6F2',
    'ansi-14': '#8CE3E8',
    'ansi-15': '#FFFFFF',
    ok: '#4ADE80',
    warn: '#F2C46D',
    'warn-soft': 'rgba(242,196,109,.07)',
    'warn-line': 'rgba(242,196,109,.35)',
    'on-warn': '#1B1404',
    danger: '#F47174',
    'danger-soft': 'rgba(244,113,116,.08)',
    'danger-line': 'rgba(244,113,116,.35)',
    'on-danger': '#1F0809',
    busy: '#7CB4FF',
    'busy-soft': 'rgba(124,180,255,.08)',
    muted: '#5E6582',
    'series-1': '#8370EE',
    'series-1-fill': 'rgba(131,112,238,.14)',
    'series-2': '#2C9FD0',
    'series-2-fill': 'rgba(44,159,208,.14)',
    'series-3': '#D46BA6',
    'series-3-fill': 'rgba(212,107,166,.14)',
    'series-4': '#9AA65A',
    'series-4-fill': 'rgba(154,166,90,.14)',
    'shadow-pop': '0 10px 30px rgba(0,0,0,.45)',
  },
  light: {
    bg: '#F4F3EF',
    card: 'rgba(255,255,255,.86)',
    glass: 'rgba(255,255,255,.72)',
    pop: '#FFFFFF',
    hover: 'rgba(22,23,42,.05)',
    grid: 'rgba(30,32,64,.06)',
    'glow-a': 'rgba(176,124,156,.14)',
    'glow-b': 'rgba(196,160,104,.12)',
    spot: 'rgba(176,124,156,.09)',
    'seal-a': '#B07C9C',
    'seal-b': '#C4A068',
    text: '#16172A',
    'text-2': '#474B61',
    'text-3': '#5C6177',
    line: 'rgba(22,23,42,.08)',
    'line-2': 'rgba(22,23,42,.14)',
    'line-strong': '#9EA2B5',
    accent: '#5A45DD',
    'accent-soft': 'rgba(90,69,221,.10)',
    'accent-line': 'rgba(90,69,221,.50)',
    primary: '#16172A',
    'on-primary': '#FFFFFF',
    'terminal-bg': '#0B0D13',
    'terminal-text': '#D9DCE8',
    'terminal-dim': '#6E7590',
    'ansi-0': '#4B5266',
    'ansi-1': '#F47174',
    'ansi-2': '#4ADE80',
    'ansi-3': '#F2C46D',
    'ansi-4': '#7CB4FF',
    'ansi-5': '#C792EA',
    'ansi-6': '#5BD1D7',
    'ansi-7': '#D9DCE8',
    'ansi-8': '#6E7590',
    'ansi-9': '#FF8F9B',
    'ansi-10': '#86EFAC',
    'ansi-11': '#F9D98A',
    'ansi-12': '#A5CBFF',
    'ansi-13': '#DDB6F2',
    'ansi-14': '#8CE3E8',
    'ansi-15': '#FFFFFF',
    ok: '#15803D',
    warn: '#A15C07',
    'warn-soft': 'rgba(234,170,40,.10)',
    'warn-line': 'rgba(161,92,7,.35)',
    'on-warn': '#FFFFFF',
    danger: '#B42318',
    'danger-soft': 'rgba(220,38,38,.07)',
    'danger-line': 'rgba(180,35,24,.35)',
    'on-danger': '#FFFFFF',
    busy: '#1D5FD1',
    'busy-soft': 'rgba(29,95,209,.07)',
    muted: '#A3A7B8',
    'series-1': '#5A45DD',
    'series-1-fill': 'rgba(90,69,221,.10)',
    'series-2': '#1D8EC0',
    'series-2-fill': 'rgba(29,142,192,.10)',
    'series-3': '#B03F7C',
    'series-3-fill': 'rgba(176,63,124,.10)',
    'series-4': '#6B7A1F',
    'series-4-fill': 'rgba(107,122,31,.10)',
    'shadow-pop': '0 10px 30px rgba(22,23,42,.14)',
  },
} as const satisfies Record<ThemeMode, Record<string, string>>

export type TokenName = keyof (typeof palettes)['dark']

const FONT_MONO = "'JetBrains Mono', ui-monospace, monospace"
const FONT_SANS =
  "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei UI', 'Microsoft YaHei', sans-serif"

/** Naive UI overrides for one theme; the base theme (dark or default) is chosen by the caller. */
export function themeOverrides(mode: ThemeMode): GlobalThemeOverrides {
  const p = palettes[mode]
  // Sizes in rem like tokens.css (SPEC-0010): Naive UI uses these strings as
  // CSS values, so its controls follow the browser's font size too.
  const radius = '0.375rem'
  const o: GlobalThemeOverrides = {
    common: {
      fontFamily: FONT_SANS,
      fontFamilyMono: FONT_MONO,
      fontSize: '0.875rem',
      fontSizeMedium: '0.875rem',
      fontSizeSmall: '0.8125rem',
      fontSizeTiny: '0.75rem',
      borderRadius: radius,
      borderRadiusSmall: radius,
      bodyColor: p.bg,
      cardColor: p.pop,
      modalColor: p.pop,
      popoverColor: p.pop,
      tableColor: 'transparent',
      tableHeaderColor: 'transparent',
      inputColor: 'transparent',
      actionColor: p.hover,
      hoverColor: p.hover,
      borderColor: p['line-2'],
      dividerColor: p.line,
      textColorBase: p.text,
      textColor1: p.text,
      textColor2: p['text-2'],
      textColor3: p['text-3'],
      placeholderColor: p['text-3'],
      placeholderColorDisabled: p['text-3'],
      iconColor: p['text-2'],
      iconColorHover: p.text,
      primaryColor: p.accent,
      primaryColorHover: p.accent,
      primaryColorPressed: p.accent,
      primaryColorSuppl: p.accent,
      infoColor: p.busy,
      infoColorHover: p.busy,
      infoColorPressed: p.busy,
      infoColorSuppl: p.busy,
      successColor: p.ok,
      successColorHover: p.ok,
      successColorPressed: p.ok,
      successColorSuppl: p.ok,
      warningColor: p.warn,
      warningColorHover: p.warn,
      warningColorPressed: p.warn,
      warningColorSuppl: p.warn,
      errorColor: p.danger,
      errorColorHover: p.danger,
      errorColorPressed: p.danger,
      errorColorSuppl: p.danger,
    },
    Button: {
      heightTiny: '1.625rem',
      heightSmall: '1.875rem',
      heightMedium: '2.25rem',
      heightLarge: '2.5rem',
      fontWeight: '500',
      borderRadiusTiny: radius,
      borderRadiusSmall: radius,
      borderRadiusMedium: radius,
      borderRadiusLarge: radius,
      // Secondary: transparent with a strong outline.
      border: `1px solid ${p['line-strong']}`,
      borderHover: `1px solid ${p.text}`,
      borderPressed: `1px solid ${p.text}`,
      borderFocus: `1px solid ${p.text}`,
      colorHover: p.hover,
      colorPressed: p.hover,
      colorFocus: p.hover,
      textColor: p.text,
      textColorHover: p.text,
      textColorPressed: p.text,
      textColorFocus: p.text,
      // Primary: solid ink, never a status colour.
      colorPrimary: p.primary,
      colorHoverPrimary: p.primary,
      colorPressedPrimary: p.primary,
      colorFocusPrimary: p.primary,
      textColorPrimary: p['on-primary'],
      textColorHoverPrimary: p['on-primary'],
      textColorPressedPrimary: p['on-primary'],
      textColorFocusPrimary: p['on-primary'],
      borderPrimary: '1px solid transparent',
      borderHoverPrimary: '1px solid transparent',
      borderPressedPrimary: '1px solid transparent',
      borderFocusPrimary: '1px solid transparent',
      // Danger: outline in the secondary slot, solid in the primary slot.
      colorError: p.danger,
      colorHoverError: p.danger,
      colorPressedError: p.danger,
      colorFocusError: p.danger,
      textColorError: p['on-danger'],
      textColorHoverError: p['on-danger'],
      textColorPressedError: p['on-danger'],
      textColorFocusError: p['on-danger'],
      borderError: '1px solid transparent',
      borderHoverError: '1px solid transparent',
      borderPressedError: '1px solid transparent',
      borderFocusError: '1px solid transparent',
      colorSecondary: 'transparent',
      colorSecondaryHover: p.hover,
      colorSecondaryPressed: p.hover,
      colorTertiary: 'transparent',
      colorQuaternary: 'transparent',
      colorQuaternaryHover: p.hover,
      colorQuaternaryPressed: p.hover,
      textColorTextHover: p.text,
      textColorTextPressed: p.text,
      textColorTextFocus: p.text,
      textColorText: p['text-2'],
      textColorGhost: p.text,
      textColorDisabled: p['text-3'],
      colorDisabled: 'transparent',
      borderDisabled: `1px solid ${p.line}`,
      rippleColor: 'transparent',
    },
    Input: {
      heightMedium: '2.25rem',
      heightLarge: '2.5rem',
      borderRadius: radius,
      border: `1px solid ${p['line-strong']}`,
      borderHover: `1px solid ${p.accent}`,
      borderFocus: `1px solid ${p.accent}`,
      boxShadowFocus: `0 0 0 2px ${p['accent-soft']}`,
      color: 'transparent',
      colorFocus: 'transparent',
      colorDisabled: p.hover,
      textColor: p.text,
      placeholderColor: p['text-3'],
    },
    Select: {
      peers: {
        InternalSelection: {
          heightMedium: '2.25rem',
          heightLarge: '2.5rem',
          borderRadius: radius,
          border: `1px solid ${p['line-strong']}`,
          borderHover: `1px solid ${p.accent}`,
          borderActive: `1px solid ${p.accent}`,
          borderFocus: `1px solid ${p.accent}`,
          boxShadowActive: `0 0 0 2px ${p['accent-soft']}`,
          boxShadowFocus: `0 0 0 2px ${p['accent-soft']}`,
          color: 'transparent',
          colorActive: 'transparent',
          textColor: p.text,
          placeholderColor: p['text-3'],
        },
      },
    },
    Card: {
      color: p.card,
      colorModal: p.pop,
      colorEmbedded: p.hover,
      borderColor: p['line-2'],
      borderRadius: '0.875rem',
      titleFontSizeMedium: '0.875rem',
      titleFontWeight: '600',
    },
    Dialog: { color: p.pop, borderRadius: '0.875rem' },
    Modal: { color: p.pop, boxShadow: p['shadow-pop'] },
    Popover: { color: p.pop, boxShadow: p['shadow-pop'] },
    Dropdown: { color: p.pop, boxShadow: p['shadow-pop'], borderRadius: radius, optionColorHover: p.hover },
    Tooltip: { color: p.pop, textColor: p.text, boxShadow: p['shadow-pop'] },
    Drawer: { color: p.pop, boxShadow: p['shadow-pop'] },
    // Cells are opaque: a fixed column (the actions) must hide what scrolls under it.
    DataTable: {
      thColor: p.pop,
      thColorHover: p.pop,
      tdColor: p.pop,
      tdColorHover: p.pop,
      tdColorStriped: p.pop,
      tdColorSorting: p.pop,
      thColorSorting: p.pop,
      borderColor: p.line,
      thTextColor: p['text-3'],
      thFontWeight: '500',
      tdTextColor: p.text,
      borderRadius: '0.875rem',
      fontSizeSmall: '0.8125rem',
      fontSizeMedium: '0.875rem',
    },
    Tag: { borderRadius: radius },
    Switch: { railColor: p['line-strong'], railColorActive: p.accent },
    Checkbox: { color: 'transparent', border: `1px solid ${p['line-strong']}`, borderRadius: '0.25rem' },
    Radio: { buttonBorderColor: p['line-strong'] },
    Tabs: { tabTextColorLine: p['text-2'], tabTextColorActiveLine: p.text, barColor: p.accent },
    Alert: { borderRadius: radius },
  }
  return withRemSizes(mode, o)
}

/** Theme variables that are sizes: paddings, heights, widths, font and icon sizes, margins, radii. */
const SIZE_VAR = /padding|height|width|size|margin|gap|radius|offset/i
/** Borders (but not radii) and shadows stay in px. */
const NOT_SIZE_VAR = /border(?!radius)|shadow/i

/**
 * The size variables of a Naive UI component theme with every px value above
 * 2px written in rem (16px = 1rem, so identical at the default font size).
 */
export function remSizes(vars: object): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries(vars)) {
    if (typeof v !== 'string' || !SIZE_VAR.test(k) || NOT_SIZE_VAR.test(k) || !/\dpx/.test(v)) continue
    out[k] = v.replace(/(\d*\.?\d+)px/g, (m: string, n: string) =>
      Number(n) <= 2 ? m : `${Number(n) / 16}rem`,
    )
  }
  return out
}

interface ComponentTheme {
  self?: (vars: ThemeCommonVars) => object
}

/**
 * Naive UI's own sizes (button and input padding, tag height, switch and
 * checkbox size, table cell padding ...) are px in its themes, so they would
 * not follow the browser's font size (SPEC-0010). For the controls the panel
 * uses, every size variable is overridden with the same value in rem,
 * computed from Naive UI's theme with our common overrides, as Naive UI does;
 * our own overrides win.
 */
function withRemSizes(mode: ThemeMode, o: GlobalThemeOverrides): GlobalThemeOverrides {
  const common = { ...(mode === 'dark' ? commonDark : commonLight), ...o.common } as ThemeCommonVars
  const sized = (theme: ComponentTheme, own: object | undefined) => ({
    ...remSizes(theme.self?.(common) ?? {}),
    ...own,
  })
  return {
    ...o,
    Button: sized(buttonDark, o.Button),
    Input: sized(inputDark, o.Input),
    Select: {
      ...o.Select,
      peers: {
        ...o.Select?.peers,
        InternalSelection: sized(internalSelectionDark, o.Select?.peers?.InternalSelection),
      },
    },
    Tag: sized(tagDark, o.Tag),
    Switch: sized(switchDark, o.Switch),
    Checkbox: sized(checkboxDark, o.Checkbox),
    Radio: sized(radioDark, o.Radio),
    DataTable: sized(dataTableDark, o.DataTable),
  } as GlobalThemeOverrides
}
