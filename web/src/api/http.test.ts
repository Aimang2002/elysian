import { afterEach, describe, expect, it, vi } from 'vitest'

import { jsonResponse } from '@/test/fakes'

import { ApiError, buildUrl, request, resetHttpHooks, setHttpHooks } from './http'

type Call = { url: string; init: RequestInit }

function fakeFetch(...responses: Response[]) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    const r = responses.shift()
    if (!r) throw new Error('unexpected request')
    return r
  })
  return { fn: fn as unknown as typeof fetch, calls }
}

function header(c: Call, name: string): string | undefined {
  return (c.init.headers as Record<string, string>)[name]
}

afterEach(() => resetHttpHooks())

describe('request', () => {
  it('sends the CSRF token and an idempotency key on writes only', async () => {
    const f = fakeFetch(jsonResponse(200, { ok: 1 }), jsonResponse(202, { id: 'j1' }))
    setHttpHooks({ fetch: f.fn, csrfToken: () => 'csrf-1' })
    await request('GET', '/units')
    await request('POST', '/units/local/process/x/actions/start', { body: { reason: 'r' } })
    expect(header(f.calls[0]!, 'X-CSRF-Token')).toBeUndefined()
    expect(header(f.calls[0]!, 'Idempotency-Key')).toBeUndefined()
    expect(header(f.calls[1]!, 'X-CSRF-Token')).toBe('csrf-1')
    expect(header(f.calls[1]!, 'Idempotency-Key')).toMatch(/^web-[0-9a-f]{24}$/)
    expect(header(f.calls[1]!, 'Content-Type')).toBe('application/json')
    expect(f.calls[1]!.init.credentials).toBe('same-origin')
  })

  it('maps the unified error body to ApiError by code', async () => {
    const f = fakeFetch(
      jsonResponse(409, {
        error: { code: 'unit_busy', message: 'busy', hint: 'wait', details: { job_id: 'j9' } },
      }),
    )
    setHttpHooks({ fetch: f.fn })
    const err = await request('POST', '/x').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 409, code: 'unit_busy', hint: 'wait', details: { job_id: 'j9' } })
  })

  it('reports non-JSON failures and network errors with client codes', async () => {
    setHttpHooks({ fetch: fakeFetch(new Response('oops', { status: 502 })).fn })
    await expect(request('GET', '/x')).rejects.toMatchObject({ code: 'bad_response', status: 502 })
    setHttpHooks({
      fetch: vi.fn(async () => Promise.reject(new TypeError('down'))) as unknown as typeof fetch,
    })
    await expect(request('GET', '/x')).rejects.toMatchObject({ code: 'network_error' })
  })

  it('calls onUnauthenticated on 401 unless the request opts out', async () => {
    const onUnauthenticated = vi.fn()
    const body = { error: { code: 'unauthenticated', message: 'no' } }
    setHttpHooks({ fetch: fakeFetch(jsonResponse(401, body), jsonResponse(401, body)).fn, onUnauthenticated })
    await expect(request('GET', '/units')).rejects.toMatchObject({ code: 'unauthenticated' })
    expect(onUnauthenticated).toHaveBeenCalledTimes(1)
    await expect(request('GET', '/auth/me', { noAuthRedirect: true })).rejects.toMatchObject({
      code: 'unauthenticated',
    })
    expect(onUnauthenticated).toHaveBeenCalledTimes(1)
  })

  it('asks for confirmation on 428 and resends with the same idempotency key', async () => {
    const need = {
      error: { code: 'confirmation_required', message: 'confirm', details: { required: ['frp'] } },
    }
    const f = fakeFetch(jsonResponse(428, need), jsonResponse(202, { id: 'j1' }))
    const confirm = vi.fn(async () => 'frp')
    setHttpHooks({ fetch: f.fn, confirm })
    const job = await request<{ id: string }>('POST', '/units/local/process/frp/actions/stop', {
      body: { reason: 'r' },
      confirm: 'body',
    })
    expect(job.id).toBe('j1')
    expect(confirm).toHaveBeenCalledWith(['frp'])
    expect(JSON.parse(String(f.calls[1]!.init.body))).toEqual({ reason: 'r', confirm: 'frp' })
    expect(header(f.calls[1]!, 'Idempotency-Key')).toBe(header(f.calls[0]!, 'Idempotency-Key'))
  })

  it('puts confirm into the query for DELETE and stops after one retry', async () => {
    const need = {
      error: { code: 'confirmation_required', message: 'confirm', details: { required: ['frp'] } },
    }
    const f = fakeFetch(jsonResponse(428, need), jsonResponse(428, need))
    setHttpHooks({ fetch: f.fn, confirm: async () => 'wrong' })
    await expect(
      request('DELETE', '/units/local/process/frp', { query: { reason: 'x' }, confirm: 'query' }),
    ).rejects.toMatchObject({
      code: 'confirmation_required',
    })
    expect(f.calls[1]!.url).toBe('/api/v1/units/local/process/frp?reason=x&confirm=wrong')
    expect(f.calls).toHaveLength(2)
  })

  it('turns a cancelled confirmation into confirmation_cancelled without resending', async () => {
    const need = {
      error: { code: 'confirmation_required', message: 'confirm', details: { required: ['frp'] } },
    }
    const f = fakeFetch(jsonResponse(428, need))
    setHttpHooks({ fetch: f.fn, confirm: async () => null })
    await expect(request('POST', '/x', { confirm: 'body' })).rejects.toMatchObject({
      code: 'confirmation_cancelled',
    })
    expect(f.calls).toHaveLength(1)
  })

  it('does not ask for confirmation when the call did not opt in', async () => {
    const need = {
      error: { code: 'confirmation_required', message: 'confirm', details: { required: ['frp'] } },
    }
    const confirm = vi.fn(async () => 'frp')
    setHttpHooks({ fetch: fakeFetch(jsonResponse(428, need)).fn, confirm })
    await expect(request('POST', '/x')).rejects.toMatchObject({ code: 'confirmation_required' })
    expect(confirm).not.toHaveBeenCalled()
  })

  it('builds URLs without empty parameters', () => {
    expect(buildUrl('/units', { limit: 5, cursor: undefined, q: '' })).toBe('/api/v1/units?limit=5')
  })
})
