// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createApp, defineComponent, h, type App } from 'vue'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'

import { usePager, type Pager } from './usePager'

let app: App | null = null
let router: Router
let pager: Pager

async function mount(path: string): Promise<void> {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/list', component: { render: () => h('div') } }],
  })
  await router.push(path)
  const Host = defineComponent({
    setup() {
      pager = usePager('things')
      return () => h('div')
    },
  })
  app = createApp(Host).use(router)
  app.mount(document.createElement('div'))
  await router.isReady()
}

beforeEach(() => localStorage.clear())
afterEach(() => {
  app?.unmount()
  app = null
})

describe('usePager', () => {
  it('reads the page and size from the address bar, 1 and 50 by default', async () => {
    await mount('/list')
    expect([pager.page.value, pager.size.value, pager.offset.value]).toEqual([1, 50, 0])
    await router.push('/list?page=3&size=20&q=x')
    expect([pager.page.value, pager.size.value, pager.offset.value]).toEqual([3, 20, 40])
    // Nonsense falls back.
    await router.push('/list?page=-2&size=7')
    expect([pager.page.value, pager.size.value]).toEqual([1, 50])
  })

  it('opens a page as a new history entry, keeping the other parameters', async () => {
    await mount('/list?q=x')
    pager.go(2)
    await new Promise((r) => setTimeout(r, 0))
    expect(router.currentRoute.value.query).toEqual({ q: 'x', page: '2', size: '50' })
    pager.go(1)
    await new Promise((r) => setTimeout(r, 0))
    expect(router.currentRoute.value.query).toEqual({ q: 'x', size: '50' })
    router.back()
    await new Promise((r) => setTimeout(r, 10))
    expect(router.currentRoute.value.query.page).toBe('2')
  })

  it('remembers the size per list and starts again at page 1', async () => {
    await mount('/list?page=4')
    pager.setSize(100)
    await new Promise((r) => setTimeout(r, 0))
    expect(router.currentRoute.value.query).toEqual({ size: '100' })
    expect(localStorage.getItem('ops.pageSize.things')).toBe('100')
    app!.unmount()
    await mount('/list')
    expect(pager.size.value).toBe(100)
  })

  it('goes back to page 1 when a filter changes, and to the last page past the end', async () => {
    await mount('/list?page=4&size=20')
    pager.reset({ ...router.currentRoute.value.query, q: 'new' })
    await new Promise((r) => setTimeout(r, 0))
    expect(router.currentRoute.value.query).toEqual({ size: '20', q: 'new' })
    await router.push('/list?page=9&size=20')
    pager.clamp(45)
    await new Promise((r) => setTimeout(r, 0))
    expect(router.currentRoute.value.query.page).toBe('3')
  })
})
