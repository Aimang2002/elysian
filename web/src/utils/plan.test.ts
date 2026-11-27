// The start result names the units the plan brought along, taken from the
// job (SPEC-0005 3.2), so "已提交启动：A（同时启动依赖：B）" is what the
// server actually did, not what the client assumed.
import { describe, expect, it } from 'vitest'

import type { Job } from '@/api/types'
import { addedNames, nameOf } from './plan'

const job = {
  plan: {
    layers: [
      [
        { unit: 'local/systemd/worker', action: 'unit.start', added: 'dependency' },
        { unit: 'local/process/api', action: 'unit.start' },
      ],
      [{ unit: 'local/process/other', action: 'unit.start', added: 'dependency' }],
    ],
  },
} as unknown as Job

describe('plan additions', () => {
  it('takes the name from the unit id', () => {
    expect(nameOf('local/systemd/worker')).toBe('worker')
  })

  it('lists only the units added for the reason asked', () => {
    expect(addedNames(job, 'dependency')).toEqual(['worker', 'other'])
    expect(addedNames(job, 'dependent')).toEqual([])
  })

  it('answers an empty list for a job without a plan', () => {
    expect(addedNames(null, 'dependency')).toEqual([])
    expect(addedNames({} as Job, 'dependency')).toEqual([])
  })
})
