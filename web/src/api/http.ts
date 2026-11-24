// Thin fetch wrapper for /api/v1: CSRF header on writes, the unified error
// body (callers branch on `code` only), 401 handling and the
// type-the-name confirmation for protected units (428).
import type { ErrorCode } from './types'

export const API_PREFIX = '/api/v1'

/** Error codes the client itself produces in addition to the API's. */
export type ClientErrorCode = 'network_error' | 'confirmation_cancelled' | 'bad_response'

export class ApiError extends Error {
  readonly status: number
  readonly code: ErrorCode | ClientErrorCode
  readonly hint?: string
  readonly details?: Record<string, unknown>

  constructor(
    status: number,
    code: ErrorCode | ClientErrorCode,
    message: string,
    hint?: string,
    details?: Record<string, unknown>,
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.hint = hint
    this.details = details
  }
}

export interface HttpHooks {
  /** Called on 401 for requests that do not opt out. */
  onUnauthenticated: () => void
  /** Asks the user to type the names of protected units; null cancels. */
  confirm: (required: string[]) => Promise<string | null>
  /** The session's CSRF token (null for none). */
  csrfToken: () => string | null
  fetch: typeof fetch
}

function cookie(name: string): string | null {
  if (typeof document === 'undefined') return null
  for (const part of document.cookie.split(';')) {
    const [k, ...v] = part.trim().split('=')
    if (k === name) return decodeURIComponent(v.join('='))
  }
  return null
}

const defaults: HttpHooks = {
  onUnauthenticated: () => {},
  confirm: async () => null,
  csrfToken: () => cookie('ops_csrf'),
  fetch: (...args) => fetch(...args),
}

let hooks: HttpHooks = { ...defaults }

export function setHttpHooks(h: Partial<HttpHooks>): void {
  hooks = { ...hooks, ...h }
}

export function resetHttpHooks(): void {
  hooks = { ...defaults }
}

export type Query = Record<string, string | number | boolean | undefined | null>

export interface RequestOptions {
  query?: Query
  body?: unknown
  /** Raw body with its content type (for example YAML). */
  raw?: { data: string; contentType: string }
  headers?: Record<string, string>
  /** Where to put `confirm` when the server asks for it. */
  confirm?: 'body' | 'query'
  /** Do not call onUnauthenticated on 401 (login, session probe). */
  noAuthRedirect?: boolean
  idempotencyKey?: string
  signal?: AbortSignal
}

export function buildUrl(path: string, query?: Query): string {
  const params = new URLSearchParams()
  for (const [k, v] of Object.entries(query ?? {})) {
    if (v !== undefined && v !== null && v !== '') params.set(k, String(v))
  }
  const qs = params.toString()
  return API_PREFIX + path + (qs ? `?${qs}` : '')
}

export function newIdempotencyKey(): string {
  const bytes = new Uint8Array(12)
  crypto.getRandomValues(bytes)
  return 'web-' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

async function toError(res: Response): Promise<ApiError> {
  let body: unknown
  try {
    body = await res.json()
  } catch {
    body = undefined
  }
  if (isRecord(body) && isRecord(body.error) && typeof body.error.code === 'string') {
    const e = body.error
    return new ApiError(
      res.status,
      e.code as ErrorCode,
      typeof e.message === 'string' ? e.message : '',
      typeof e.hint === 'string' ? e.hint : undefined,
      isRecord(e.details) ? e.details : undefined,
    )
  }
  return new ApiError(res.status, 'bad_response', `HTTP ${res.status}`)
}

/** Performs one API call and returns the decoded JSON (undefined for 204). */
export async function request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
  const write = method !== 'GET' && method !== 'HEAD'
  const key = write ? (opts.idempotencyKey ?? newIdempotencyKey()) : undefined
  return send<T>(method, path, opts, key, false)
}

async function send<T>(
  method: string,
  path: string,
  opts: RequestOptions,
  key: string | undefined,
  confirmed: boolean,
): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json', ...opts.headers }
  let body: string | undefined
  if (opts.raw) {
    body = opts.raw.data
    headers['Content-Type'] = opts.raw.contentType
  } else if (opts.body !== undefined) {
    body = JSON.stringify(opts.body)
    headers['Content-Type'] = 'application/json'
  }
  if (method !== 'GET' && method !== 'HEAD') {
    const csrf = hooks.csrfToken()
    if (csrf) headers['X-CSRF-Token'] = csrf
    if (key) headers['Idempotency-Key'] = key
  }
  let res: Response
  try {
    res = await hooks.fetch(buildUrl(path, opts.query), {
      method,
      headers,
      body,
      credentials: 'same-origin',
      signal: opts.signal,
    })
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, 'network_error', e instanceof Error ? e.message : String(e))
  }
  if (res.ok) {
    if (res.status === 204) return undefined as T
    try {
      return (await res.json()) as T
    } catch {
      throw new ApiError(res.status, 'bad_response', 'invalid JSON response')
    }
  }
  const err = await toError(res)
  if (err.code === 'unauthenticated' && !opts.noAuthRedirect) {
    hooks.onUnauthenticated()
  }
  if (err.code === 'confirmation_required' && opts.confirm && !confirmed) {
    const required = Array.isArray(err.details?.required)
      ? (err.details.required as unknown[]).map(String)
      : []
    const value = await hooks.confirm(required)
    if (value === null) {
      throw new ApiError(err.status, 'confirmation_cancelled', err.message, err.hint, err.details)
    }
    const next: RequestOptions = { ...opts }
    if (opts.confirm === 'body') {
      next.body = { ...(isRecord(opts.body) ? opts.body : {}), confirm: value }
    } else {
      next.query = { ...opts.query, confirm: value }
    }
    return send<T>(method, path, next, key, true)
  }
  throw err
}
