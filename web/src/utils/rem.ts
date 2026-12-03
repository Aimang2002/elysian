// Sizes are relative (SPEC-0010, design guide 2.6): CSS uses rem. A few
// APIs only take numbers in px (canvas fonts and axes in uPlot, Naive UI's
// table columns, whose fixed-column offsets are summed as numbers); they get
// rem converted at the current root font size, so they follow the browser's
// font size like the rest of the page. At the default 16px root the result
// is the old pixel value.

/** The root font size in px: 16 unless the browser's font size was changed. */
export function rootPx(): number {
  if (typeof document === 'undefined' || typeof getComputedStyle !== 'function') return 16
  const px = Number.parseFloat(getComputedStyle(document.documentElement).fontSize)
  return px > 0 ? px : 16
}

/** A rem length in px, for APIs that take numbers. */
export function remPx(rem: number): number {
  return rem * rootPx()
}

/** A size given in old pixel units (16 = 1rem) as a CSS rem length. */
export function remOf(px: number): string {
  return `${px / 16}rem`
}
