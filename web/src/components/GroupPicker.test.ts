// @vitest-environment happy-dom
//
// The group picker shared by the unit form and the adopt dialog: existing
// groups are offered; a name that is not one of them is flagged as a new
// group, so a typo ("btо" for "bot") is visible before saving.
import { describe, expect, it } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'

import { i18n } from '@/i18n'

import GroupPicker from './GroupPicker.vue'

async function mount(value: string) {
  const v = ref(value)
  const el = document.createElement('div')
  document.body.append(el)
  createApp({
    render: () =>
      h(GroupPicker, {
        value: v.value,
        groups: ['bot', 'tools', ''],
        'onUpdate:value': (x: string) => (v.value = x),
      }),
  })
    .use(i18n)
    .mount(el)
  await nextTick()
  return { el, v }
}

describe('GroupPicker', () => {
  it('shows an existing group without a warning', async () => {
    const { el } = await mount('bot')
    expect(el.textContent).toContain('bot')
    expect(el.querySelector('[data-group-new]')).toBeNull()
  })
  it('flags a name that is not an existing group as new', async () => {
    const { el } = await mount('bto')
    expect(el.querySelector('[data-group-new]')!.textContent).toContain('将新建分组"bto"')
    expect(el.textContent).toContain('新建分组 bto')
  })
  it('is empty without a value', async () => {
    const { el } = await mount('')
    expect(el.querySelector('[data-group-new]')).toBeNull()
  })
})
