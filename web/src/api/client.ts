// Typed API operations (one function per operation in api/openapi.yaml
// that the UI uses).
import { ApiError, request } from './http'
import type {
  BatchAction,
  BatchTargets,
  BootSession,
  Group,
  GroupDoc,
  Job,
  LogLine,
  Me,
  Node,
  OpsEvent,
  Overview,
  Page,
  PageQuery,
  Sparklines,
  StatsSample,
  Token,
  TokenCreated,
  TokenCreateRequest,
  JsonSchema,
  ProviderInfo,
  UnitAction,
  UnitDoc,
  UnitView,
  AdoptRequest,
  DiscoveredList,
  ObjectRef,
  Alert,
  AlertPage,
  AlertQuery,
  AlertRule,
  AlertRuleUpdate,
  AlertTimelineEntry,
  ChannelTestResult,
  NotifyChannels,
  NotifyChannelsUpdate,
  NotifyRoutes,
  NotifyRoutesUpdate,
  Silence,
  SilenceRequest,
  ApprovalDetail,
  ApprovalPage,
  Automation,
  AgentCreated,
  AgentList,
  AgentRequest,
  AuditEntry,
  Runbook,
  HostSeriesResult,
  HostSnapshot,
  HostTop,
} from './types'

/** Path of a unit; ids are node/provider/name and map to three segments. */
export function unitPath(id: string): string {
  return '/units/' + id.split('/').map(encodeURIComponent).join('/')
}

/** Path of a discovered object. */
export function objectPath(o: ObjectRef): string {
  return `/discovered/${encodeURIComponent(o.provider)}/${encodeURIComponent(o.name)}`
}

export interface ChangeOptions {
  reason?: string
  dryRun?: boolean
}

export interface ActionOptions extends ChangeOptions {
  /** start: also turn on start-on-boot; stop: also turn it off. */
  setBoot?: boolean
  /** The names of the protected units the caller confirmed (ADR-0013: an access path restart always asks). */
  confirm?: string[]
  /** stop of an access path unit: schedule an automatic restore, e.g. "10m". */
  restoreIn?: string
  /** start: also start dependencies that are not running (SPEC-0005 3.2). */
  withDependencies?: boolean
  /** stop: also stop the running units that depend on it. */
  withDependents?: boolean
}

export const api = {
  login: (username: string, password: string) =>
    request<Me>('POST', '/auth/login', { body: { username, password }, noAuthRedirect: true }),
  logout: () => request<void>('POST', '/auth/logout'),
  me: () => request<Me>('GET', '/auth/me', { noAuthRedirect: true }),
  /** False once the session has ended; the 401 also sends the page to the login. Other failures count as signed in. */
  signedIn: () =>
    request<Me>('GET', '/auth/me').then(
      () => true,
      (e: unknown) => !(e instanceof ApiError && e.status === 401),
    ),
  changePassword: (current_password: string, new_password: string) =>
    request<void>('POST', '/auth/password', { body: { current_password, new_password } }),

  /** Every unit: without paging parameters the API returns them all. */
  async listUnits(): Promise<UnitView[]> {
    const page: Page<UnitView> = await request('GET', '/units')
    return page.items
  },
  getUnit: (id: string) => request<UnitView>('GET', unitPath(id)),
  unitAction: (id: string, action: UnitAction, o: ActionOptions = {}) =>
    request<Job>('POST', `${unitPath(id)}/actions/${action}`, {
      body: {
        reason: o.reason,
        dry_run: o.dryRun,
        ...(o.confirm?.length ? { confirm: o.confirm.join(',') } : {}),
        ...(o.restoreIn && action === 'stop' ? { restore_in: o.restoreIn } : {}),
        ...(o.setBoot && action === 'start' ? { enable_boot: true } : {}),
        ...(o.setBoot && action === 'stop' ? { disable_boot: true } : {}),
        ...(o.withDependencies && action === 'start' ? { with_dependencies: true } : {}),
        ...(o.withDependents && action === 'stop' ? { with_dependents: true } : {}),
      },
      confirm: 'body',
    }),
  createUnit: (doc: UnitDoc, o: ChangeOptions = {}) =>
    request<Job>('POST', '/units', { body: doc, query: { dry_run: o.dryRun, reason: o.reason } }),
  updateUnit: (id: string, doc: UnitDoc, o: ChangeOptions & { restart?: boolean } = {}) =>
    request<Job>('PUT', unitPath(id), {
      body: doc,
      query: { dry_run: o.dryRun, reason: o.reason, restart: o.restart },
      confirm: 'query',
    }),
  unitSchema: () => request<{ schema: JsonSchema }>('GET', '/schemas/unit'),
  providers: () => request<{ items: ProviderInfo[] }>('GET', '/providers'),
  healthz: () => request<{ status: string; version: string }>('GET', '/healthz', { noAuthRedirect: true }),
  nodes: () => request<{ items: Node[] }>('GET', '/nodes'),
  sparklines: () => request<Sparklines>('GET', '/stats/sparklines'),
  host: () => request<HostSnapshot>('GET', '/host'),
  hostSeries: (range: string, metrics: string[] = []) =>
    request<HostSeriesResult>('GET', '/host/series', {
      query: { range, metrics: metrics.length ? metrics.join(',') : undefined },
    }),
  hostTop: (by: 'cpu' | 'mem' | 'gpu_mem', limit = 5) =>
    request<HostTop>('GET', '/host/top', { query: { by, limit } }),
  deleteUnit: (id: string, o: ChangeOptions = {}) =>
    request<Job>('DELETE', unitPath(id), {
      query: { reason: o.reason, dry_run: o.dryRun },
      confirm: 'query',
    }),
  /**
   * A batch operation. With dryRun the planned job is the preview; confirm
   * lists the protected units the user typed (comma-separated by the API).
   */
  batch: (
    action: BatchAction,
    targets: BatchTargets,
    o: ChangeOptions & { confirm?: string[]; withDependencies?: boolean; withDependents?: boolean } = {},
  ) =>
    request<Job>('POST', '/actions/batch', {
      body: {
        action,
        targets,
        reason: o.reason,
        dry_run: o.dryRun,
        ...(o.confirm?.length ? { confirm: o.confirm.join(',') } : {}),
        ...(o.withDependencies && action === 'start' ? { with_dependencies: true } : {}),
        ...(o.withDependents && action === 'stop' ? { with_dependents: true } : {}),
      },
      confirm: 'body',
    }),
  listGroups: () => request<{ items: Group[] }>('GET', '/groups'),
  putGroup: (name: string, doc: GroupDoc) =>
    request<GroupDoc>('PUT', `/groups/${encodeURIComponent(name)}`, { body: doc }),
  deleteGroup: (name: string) => request<void>('DELETE', `/groups/${encodeURIComponent(name)}`),
  unitEvents: (id: string, q: PageQuery = {}) =>
    request<Page<OpsEvent>>('GET', `${unitPath(id)}/events`, { query: { ...q } }),
  unitLogs: (id: string, tail = 200) =>
    request<{ lines: LogLine[] }>('GET', `${unitPath(id)}/logs`, { query: { tail } }),
  unitStats: (id: string, range?: '15m' | '1h' | '6h' | '24h' | '7d' | '30d') =>
    request<{ range: string; interval: string; minutes_until?: string; samples: StatsSample[] }>(
      'GET',
      `${unitPath(id)}/stats`,
      {
        query: { range },
      },
    ),

  overview: () => request<Overview>('GET', '/overview'),
  listJobs: (q: PageQuery = {}) => request<Page<Job>>('GET', '/jobs', { query: { ...q } }),
  getJob: (id: string) => request<Job>('GET', `/jobs/${encodeURIComponent(id)}`),
  listBoots: (q: PageQuery = {}) => request<Page<BootSession>>('GET', '/boots', { query: { ...q } }),
  getBoot: (id: string) => request<BootSession>('GET', `/boots/${encodeURIComponent(id)}`),
  simulateBoot: () => request<BootSession>('POST', '/dev/simulate-boot'),

  listDiscovered: (includeIgnored = true) =>
    request<DiscoveredList>('GET', '/discovered', { query: { include_ignored: includeIgnored } }),
  adopt: (o: ObjectRef, body: AdoptRequest, opts: ChangeOptions = {}) =>
    request<Job>('POST', `${objectPath(o)}/adopt`, { body, query: { dry_run: opts.dryRun } }),
  ignore: (o: ObjectRef) => request<Job>('POST', `${objectPath(o)}/ignore`),
  unignore: (o: ObjectRef) => request<Job>('POST', `${objectPath(o)}/unignore`),
  adoptBatch: (items: Array<{ object: ObjectRef } & AdoptRequest>) =>
    request<Job>('POST', '/discovered/adopt', { body: { items } }),
  ignoreBatch: (objects: ObjectRef[]) =>
    request<Job>('POST', '/discovered/ignore', { body: { items: objects.map((object) => ({ object })) } }),

  listAlerts: (q: AlertQuery = {}) => request<AlertPage>('GET', '/alerts', { query: { ...q } }),
  getAlert: (id: string, q: PageQuery = {}) =>
    request<{ alert: Alert; timeline: AlertTimelineEntry[]; total: number }>(
      'GET',
      `/alerts/${encodeURIComponent(id)}`,
      { query: { ...q } },
    ),
  ackAlert: (id: string) => request<Alert>('POST', `/alerts/${encodeURIComponent(id)}/ack`),
  listAlertRules: () => request<{ items: AlertRule[]; problems: string[] }>('GET', '/alert-rules'),
  putAlertRule: (name: string, body: AlertRuleUpdate) =>
    request<AlertRule>('PUT', `/alert-rules/${encodeURIComponent(name)}`, { body }),
  listSilences: () => request<{ items: Silence[] }>('GET', '/silences'),
  createSilence: (body: SilenceRequest) => request<Silence>('POST', '/silences', { body }),
  deleteSilence: (id: string) => request<void>('DELETE', `/silences/${encodeURIComponent(id)}`),
  getChannels: () => request<NotifyChannels>('GET', '/notify/channels'),
  putChannels: (body: NotifyChannelsUpdate) => request<NotifyChannels>('PUT', '/notify/channels', { body }),
  getRoutes: () => request<NotifyRoutes>('GET', '/notify/routes'),
  putRoutes: (body: NotifyRoutesUpdate) => request<NotifyRoutes>('PUT', '/notify/routes', { body }),
  testChannel: (name: string) =>
    request<ChannelTestResult>('POST', `/notify/channels/${encodeURIComponent(name)}/test`),

  listApprovals: (q: { state?: string; cursor?: string } & PageQuery = {}) =>
    request<ApprovalPage>('GET', '/approvals', { query: { ...q } }),
  getApproval: (id: string) => request<ApprovalDetail>('GET', `/approvals/${encodeURIComponent(id)}`),
  approve: (id: string, comment?: string) =>
    request<ApprovalDetail>('POST', `/approvals/${encodeURIComponent(id)}/approve`, {
      body: comment ? { comment } : {},
    }),
  reject: (id: string, comment: string) =>
    request<ApprovalDetail>('POST', `/approvals/${encodeURIComponent(id)}/reject`, { body: { comment } }),
  getAutomation: () => request<Automation>('GET', '/automation'),
  pauseAutomation: (reason?: string) =>
    request<Automation>('POST', '/automation/pause', { body: reason ? { reason } : {} }),
  resumeAutomation: (reason?: string) =>
    request<Automation>('POST', '/automation/resume', { body: reason ? { reason } : {} }),

  listAgents: () => request<AgentList>('GET', '/agents'),
  createAgent: (body: AgentRequest) => request<AgentCreated>('POST', '/agents', { body }),
  deleteAgent: (name: string) => request<void>('DELETE', `/agents/${encodeURIComponent(name)}`),
  rotateAgentCredential: (name: string, expiresIn?: string) =>
    request<AgentCreated>('POST', `/agents/${encodeURIComponent(name)}/credential`, {
      body: expiresIn ? { expires_in: expiresIn } : {},
    }),
  revokeAgentCredential: (name: string) =>
    request<void>('DELETE', `/agents/${encodeURIComponent(name)}/credential`),
  listAudit: (q: { chain?: string; cursor?: string } & PageQuery = {}) =>
    request<Page<AuditEntry>>('GET', '/audit', { query: { ...q } }),

  listRunbooks: () => request<{ items: Runbook[] }>('GET', '/runbooks'),
  putRunbook: (name: string, enabled: boolean) =>
    request<Runbook>('PUT', `/runbooks/${encodeURIComponent(name)}`, { body: { enabled } }),

  listTokens: () => request<{ items: Token[] }>('GET', '/tokens'),
  createToken: (req: TokenCreateRequest) => request<TokenCreated>('POST', '/tokens', { body: req }),
  revokeToken: (id: string) => request<void>('DELETE', `/tokens/${encodeURIComponent(id)}`),
}

export type Api = typeof api
