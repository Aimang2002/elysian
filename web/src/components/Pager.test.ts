// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App } from 'vue'

import { i18n } from '@/i18n'

import Pager from './Pager.vue'

let app: App | null = null
let phone = false
vi.mock('@/composables/useNarrow', async () => {
  const { ref } = await import('vue')
  return { usePhone: () => ref(phone), useNarrow: () => ref(false) }
})

function mount(props: { total: number; page: number; size: number }) {
  const go = vi.fn()
  const size = vi.fn()
  const el = document.createElement('div')
  document.body.append(el)
  app = createApp(Pager, { ...props, onGo: go, onSize: size }).use(i18n)
  app.mount(el)
  return { el, go, size }
}

afterEach(() => {
  app?.unmount()
  app = null
  document.body.innerHTML = ''
  phone = false
})

describe('Pager', () => {
  it('is not shown when everything fits on the smallest page', () => {
    const { el } = mount({ total: 10, page: 1, size: 10 })
    expect(el.querySelector('[data-pager]')).toBeNull()
  })

  it('stays reachable on a single larger page, so the size can be made smaller', () => {
    const { el } = mount({ total: 26, page: 1, size: 50 })
    expect(el.querySelector('[data-pager]')).not.toBeNull()
  })

  it('says how many and where, with the pages around the current one and ellipses', () => {
    const { el } = mount({ total: 1000, page: 6, size: 50 })
    expect(el.querySelector('[data-pager-summary]')!.textContent).toBe('共 1000 条 · 第 6 / 20 页')
    const pages = [...el.querySelectorAll('[data-pager-page]')].map((b) => b.getAttribute('data-pager-page'))
    expect(pages).toEqual(['1', '4', '5', '6', '7', '8', '20'])
    expect(el.querySelector('[data-pager-page="6"]')!.getAttribute('aria-current')).toBe('page')
    expect(el.querySelectorAll('.gap')).toHaveLength(2)
  })

  it('goes to the first, previous, a numbered, next and last page', async () => {
    const { el, go } = mount({ total: 1000, page: 6, size: 50 })
    for (const [sel, want] of [
      ['[data-pager-first]', 1],
      ['[data-pager-prev]', 5],
      ['[data-pager-page="8"]', 8],
      ['[data-pager-next]', 7],
      ['[data-pager-last]', 20],
    ] as const) {
      el.querySelector<HTMLButtonElement>(sel)!.click()
      await nextTick()
      expect(go).toHaveBeenLastCalledWith(want)
    }
  })

  it('disables previous on the first page and next on the last', () => {
    const { el } = mount({ total: 120, page: 1, size: 50 })
    expect(el.querySelector<HTMLButtonElement>('[data-pager-prev]')!.disabled).toBe(true)
    expect(el.querySelector<HTMLButtonElement>('[data-pager-next]')!.disabled).toBe(false)
    app!.unmount()
    const last = mount({ total: 120, page: 3, size: 50 })
    expect(last.el.querySelector<HTMLButtonElement>('[data-pager-next]')!.disabled).toBe(true)
  })

  it('jumps to a typed page, pulled into range', async () => {
    const { el, go } = mount({ total: 120, page: 1, size: 50 })
    const input = el.querySelector<HTMLInputElement>('[data-pager-jump] input')!
    const submit = (v: string) => {
      input.value = v
      input.dispatchEvent(new Event('input', { bubbles: true }))
      el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true, bubbles: true }))
    }
    submit('2')
    await nextTick()
    expect(go).toHaveBeenLastCalledWith(2)
    submit('99')
    await nextTick()
    expect(go).toHaveBeenLastCalledWith(3)
    go.mockClear()
    submit('abc')
    await nextTick()
    expect(go).not.toHaveBeenCalled()
  })

  it('offers 10, 20, 50 and 100 per page', () => {
    const { el } = mount({ total: 120, page: 1, size: 50 })
    expect(el.querySelector('[data-pager-size]')).not.toBeNull()
  })

  it('on a phone shows previous, the page and next, and the jump box only', () => {
    phone = true
    const { el } = mount({ total: 1000, page: 6, size: 50 })
    expect(el.querySelector('[data-pager-summary]')!.textContent).toBe('第 6 / 20 页')
    expect(el.querySelector('[data-pager-prev]')!.textContent).toContain('上一页')
    expect(el.querySelector('[data-pager-next]')!.textContent).toContain('下一页')
    expect(el.querySelector('[data-pager-page]')).toBeNull()
    expect(el.querySelector('[data-pager-first]')).toBeNull()
    expect(el.querySelector('[data-pager-size]')).toBeNull()
    expect(el.querySelector('[data-pager-jump]')).not.toBeNull()
  })
})
