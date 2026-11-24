// Typed API operations (one function per operation in api/openapi.yaml
// that the UI uses).
import { request } from './http'
import type {
  BootSession,
  Job,
  LogLine,
  Me,
  OpsEvent,
  Overview,
  Page,
  StatsSample,
  Token,
  TokenCreated,
  TokenCreateRequest,
  UnitAction,
  UnitView,
} from './types'

/** Path of a unit; ids are node/provider/name and map to three segments. */
export function unitPath(id: string): string {
  return '/units/' + id.split('/').map(encodeURIComponent).join('/')
}

export interface ChangeOptions {
  reason?: string
  dryRun?: boolean
}

export const api = {
  login: (username: string, password: string) =>
    request<Me>('POST', '/auth/login', { body: { username, password }, noAuthRedirect: true }),
  logout: () => request<void>('POST', '/auth/logout'),
  me: () => request<Me>('GET', '/auth/me', { noAuthRedirect: true }),
  changePassword: (current_password: string, new_password: string) =>
    request<void>('POST', '/auth/password', { body: { current_password, new_password } }),

  async listUnits(): Promise<UnitView[]> {
    const all: UnitView[] = []
    let cursor: string | undefined
    do {
      const page: Page<UnitView> = await request('GET', '/units', { query: { limit: 500, cursor } })
      all.push(...page.items)
      cursor = page.next_cursor
    } while (cursor)
    return all
  },
  getUnit: (id: string) => request<UnitView>('GET', unitPath(id)),
  unitAction: (id: string, action: UnitAction, o: ChangeOptions = {}) =>
    request<Job>('POST', `${unitPath(id)}/actions/${action}`, {
      body: { reason: o.reason, dry_run: o.dryRun },
      confirm: 'body',
    }),
  deleteUnit: (id: string, o: ChangeOptions = {}) =>
    request<Job>('DELETE', unitPath(id), {
      query: { reason: o.reason, dry_run: o.dryRun },
      confirm: 'query',
    }),
  batch: (action: UnitAction, ids: string[], o: ChangeOptions = {}) =>
    request<Job>('POST', '/actions/batch', {
      body: { action, targets: { ids }, reason: o.reason, dry_run: o.dryRun },
      confirm: 'body',
    }),
  unitEvents: (id: string, cursor?: string, limit = 50) =>
    request<Page<OpsEvent>>('GET', `${unitPath(id)}/events`, { query: { cursor, limit } }),
  unitLogs: (id: string, tail = 200) =>
    request<{ lines: LogLine[] }>('GET', `${unitPath(id)}/logs`, { query: { tail } }),
  unitStats: (id: string) =>
    request<{ interval: string; samples: StatsSample[] }>('GET', `${unitPath(id)}/stats`),

  overview: () => request<Overview>('GET', '/overview'),
  listJobs: (cursor?: string, limit = 50) => request<Page<Job>>('GET', '/jobs', { query: { cursor, limit } }),
  getJob: (id: string) => request<Job>('GET', `/jobs/${encodeURIComponent(id)}`),
  listBoots: () => request<Page<BootSession>>('GET', '/boots', { query: { limit: 10 } }),

  listTokens: () => request<{ items: Token[] }>('GET', '/tokens'),
  createToken: (req: TokenCreateRequest) => request<TokenCreated>('POST', '/tokens', { body: req }),
  revokeToken: (id: string) => request<void>('DELETE', `/tokens/${encodeURIComponent(id)}`),
}

export type Api = typeof api
