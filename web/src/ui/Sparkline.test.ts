// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, type App } from 'vue'

import { i18n } from '@/i18n'

import Sparkline from './Sparkline.vue'

let app: App | null = null
afterEach(() => {
  app?.unmount()
  app = null
  document.body.innerHTML = ''
})

function render(props: Record<string, unknown>): SVGSVGElement {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp(Sparkline, props).use(i18n)
  app.mount(el)
  return el.querySelector('svg')!
}

const y = (points: string): number[] => points.split(' ').map((p) => Number(p.split(',')[1]))

describe('Sparkline', () => {
  it('is one svg with one polyline of one point per value', () => {
    const svg = render({ values: [0, 10, 20, 10] })
    expect(svg.getAttribute('role')).toBe('img')
    expect(svg.getAttribute('viewBox')).toBe('0 0 96 24')
    const lines = svg.querySelectorAll('polyline')
    expect(lines).toHaveLength(1)
    const pts = lines[0]!.getAttribute('points')!.split(' ')
    expect(pts).toHaveLength(4)
    expect(pts[0]!.startsWith('0.0,')).toBe(true)
    expect(pts[3]!.startsWith('96.0,')).toBe(true)
  })

  it('is drawn at the size it is given, with a viewBox of the same size (a phone row: 56x20)', () => {
    const svg = render({ values: [1, 5, 3], width: 56, height: 20 })
    expect(svg.getAttribute('viewBox')).toBe('0 0 56 20')
    expect(svg.getAttribute('width')).toBe('56')
    expect(svg.getAttribute('height')).toBe('20')
    const xs = svg
      .querySelector('polyline')!
      .getAttribute('points')!
      .split(' ')
      .map((p) => Number(p.split(',')[0]))
    expect(xs[xs.length - 1]).toBe(56)
  })

  it('draws higher values higher, with the top of the scale at the highest value', () => {
    const [a, b, c] = y(
      render({ values: [0, 10, 20] })
        .querySelector('polyline')!
        .getAttribute('points')!,
    )
    expect(a!).toBeGreaterThan(b!)
    expect(b!).toBeGreaterThan(c!)
    expect(c!).toBeLessThan(4) // the maximum sits at the top, inside the padding
  })

  it('keeps a near-idle process flat instead of magnifying noise', () => {
    const ys = y(
      render({ values: [0.2, 0.4, 0.3] })
        .querySelector('polyline')!
        .getAttribute('points')!,
    )
    expect(Math.max(...ys) - Math.min(...ys)).toBeLessThan(1)
  })

  it('breaks the line at an empty bucket instead of interpolating', () => {
    const svg = render({ values: [5, 6, null, null, 7, 8, 9] })
    const lines = [...svg.querySelectorAll('polyline')]
    expect(lines.map((l) => l.getAttribute('points')!.split(' ').length)).toEqual([2, 3])
  })

  it('draws a lone value as a small circle, never as a zero-length polyline', () => {
    const svg = render({ values: [null, 5, null, null], tone: 'warn' })
    expect(svg.querySelectorAll('polyline')).toHaveLength(0)
    const dots = svg.querySelectorAll('circle')
    expect(dots).toHaveLength(1)
    expect(dots[0]!.getAttribute('r')).toBe('1.6')
    expect(svg.classList.contains('spark-warn')).toBe(true)
  })

  it('draws a one-point run next to a longer run as a circle plus a polyline', () => {
    const svg = render({ values: [1, null, 5, 6, 7] })
    expect(svg.querySelectorAll('circle')).toHaveLength(1)
    expect(svg.querySelectorAll('polyline')).toHaveLength(1)
  })

  it('without data draws one flat line on the floor in the quiet colour', () => {
    for (const values of [null, [], [null, null, null]]) {
      const svg = render({ values })
      expect(svg.classList.contains('spark-muted')).toBe(true)
      const lines = svg.querySelectorAll('polyline')
      expect(lines).toHaveLength(1)
      expect(new Set(y(lines[0]!.getAttribute('points')!))).toEqual(new Set([23]))
      expect(svg.getAttribute('aria-label')).toBe('近一小时 CPU：暂无数据')
      app?.unmount()
    }
  })

  it('takes the colour of the row state and names the maximum for assistive technology', () => {
    const svg = render({ values: [1, 12.4, 3], tone: 'warn' })
    expect(svg.classList.contains('spark-warn')).toBe(true)
    expect(svg.getAttribute('aria-label')).toBe('近一小时 CPU，最高 12%')
  })
})
