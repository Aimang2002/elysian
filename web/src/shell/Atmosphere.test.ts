// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App } from 'vue'

import Atmosphere from './Atmosphere.vue'

let app: App | null = null
let frames: FrameRequestCallback[] = []

/** matchMedia that answers the two queries the layer asks. */
function media(opts: { fine: boolean; reduce: boolean }): void {
  window.matchMedia = vi.fn((q: string) => ({
    matches: q.includes('pointer: fine') ? opts.fine : q.includes('reduced-motion') ? opts.reduce : false,
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia
}

function mount(): HTMLElement {
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp(Atmosphere)
  app.mount(el)
  return el
}

const spot = () => document.querySelector<HTMLElement>('[data-spot]')!
const move = (x: number, y: number) =>
  window.dispatchEvent(new PointerEvent('pointermove', { clientX: x, clientY: y, pointerType: 'mouse' }))

beforeEach(() => {
  frames = []
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
  vi.stubGlobal('cancelAnimationFrame', () => {})
})
afterEach(() => {
  app?.unmount()
  app = null
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('Atmosphere', () => {
  it('is a decoration: hidden from assistive technology and ignoring the pointer', () => {
    media({ fine: true, reduce: false })
    const el = mount().querySelector('[data-atmosphere]')!
    expect(el.getAttribute('aria-hidden')).toBe('true')
    // grid, two glows and the spotlight
    expect(el.children).toHaveLength(4)
  })

  it('moves the spotlight with a transform, one paint per frame however many events arrive', async () => {
    media({ fine: true, reduce: false })
    mount()
    move(100, 200)
    move(300, 400)
    move(500, 600)
    expect(frames).toHaveLength(1)
    frames.shift()!(0)
    expect(spot().style.transform).toBe('translate3d(500px, 600px, 0)')
    await nextTick()
    expect(spot().classList.contains('on')).toBe(true)
    // Only the transform changes: no layout properties are written.
    expect(spot().style.left).toBe('')
    expect(spot().style.top).toBe('')
  })

  it('shows no spotlight on a touch screen (no precise pointer)', () => {
    media({ fine: false, reduce: false })
    mount()
    move(100, 100)
    expect(frames).toHaveLength(0)
    expect(spot().classList.contains('on')).toBe(false)
  })

  it('shows no spotlight when the user asks for reduced motion', () => {
    media({ fine: true, reduce: true })
    mount()
    move(100, 100)
    expect(frames).toHaveLength(0)
    expect(spot().classList.contains('on')).toBe(false)
  })

  it('stops listening when it goes away', () => {
    media({ fine: true, reduce: false })
    mount()
    app!.unmount()
    app = null
    move(10, 10)
    expect(frames).toHaveLength(0)
  })
})
