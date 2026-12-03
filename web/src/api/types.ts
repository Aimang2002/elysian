// Convenience aliases over the generated OpenAPI types. Never edit
// schema.d.ts by hand: run `pnpm gen` after changing api/openapi.yaml.
import type { components } from './schema'

type S = components['schemas']

export type UnitView = S['UnitView']
export type UnitSpec = S['UnitSpec']
export type UnitStatus = S['Status']
export type Phase = S['Phase']
export type Health = S['Health']
export type Intent = S['Intent']
export type Sync = S['Sync']
export type Capability = S['Capability']
export type Job = S['Job']
export type PlanWarning = S['PlanWarning']
export type JobState = S['JobState']
export type OpsEvent = S['Event']
export type LogLine = S['LogLine']
export type StatsSample = S['StatsSample']
export type Me = S['Me']
export type Principal = S['Principal']
export type Token = S['Token']
export type TokenCreated = S['TokenCreated']
export type TokenCreateRequest = S['TokenCreateRequest']
export type PermissionName = S['Permission']
export type Statement = S['Statement']
export type PermissionResources = S['PermissionResources']
export type EffectivePermissions = S['EffectivePermissions']
export type Overview = S['Overview']
export type BootSession = S['BootSession']
export type SpecProblem = S['SpecProblem']
export type ErrorCode = S['ErrorCode']
export type ErrorBody = S['ErrorBody']
export type ExitInfo = S['ExitInfo']
export type ProviderInfo = S['ProviderInfo']
export type ProviderDisplay = S['ProviderDisplay']
export type Node = S['Node']
export type Sparklines = S['Sparklines']
export type HostSnapshot = S['HostSnapshot']
export type HostGPU = S['HostGPU']
export type HostSeries = S['HostSeries']
export type HostSeriesResult = S['HostSeriesResult']
export type HostTop = S['HostTop']
export type Template = S['Template']
export type FieldError = S['FieldError']
export type Preflight = S['Preflight']
export type PreflightIssue = S['PreflightIssue']
export type PreflightEffect = S['PreflightEffect']
export type JobStep = S['JobStep']
export type Group = S['Group']
export type GroupDoc = S['GroupDoc']
export type BootUnit = S['BootUnit']
export type BootSummary = S['BootSummary']
export type Discovered = S['Discovered']
export type DiscoveredList = S['DiscoveredList']
export type DiscoveryProvider = S['DiscoveryProvider']
export type IgnoredObject = S['IgnoredObject']
export type ObjectRef = S['ObjectRef']
export type AdoptRequest = S['AdoptRequest']
export type Severity = S['Severity']
export type AlertState = S['AlertState']
export type Alert = S['Alert']
export type AlertCounts = S['AlertCounts']
export type AlertTimelineEntry = S['AlertTimelineEntry']
export type AlertRule = S['AlertRule']
export type AlertRuleUpdate = S['AlertRuleUpdate']
export type Silence = S['Silence']
export type SilenceMatch = S['SilenceMatch']
export type SilenceRequest = S['SilenceRequest']
export type ChannelConfig = S['ChannelConfig']
export type ChannelView = S['ChannelView']
export type NotifyChannels = S['NotifyChannels']
export type NotifyChannelsUpdate = S['NotifyChannelsUpdate']
export type NotifyRoutes = S['NotifyRoutes']
export type NotifyRoutesUpdate = S['NotifyRoutesUpdate']
export type Route = S['Route']
export type QuietHours = S['QuietHours']
export type ChannelTestResult = S['ChannelTestResult']
export type Conditions = S['Conditions']
export type StatementUsage = S['StatementUsage']
export type Automation = S['Automation']
export type Approval = S['Approval']
export type ApprovalState = S['ApprovalState']
export type ApprovalDetail = S['ApprovalDetail']
export type Plan = S['Plan']
export type Agent = S['Agent']
export type AgentCreated = S['AgentCreated']
export type AgentRequest = S['AgentRequest']
export type AuditEntry = S['AuditEntry']
export type Runbook = S['Runbook']

/** GET /agents. */
export interface AgentList {
  items: Agent[]
  templates: { name: 'ai_ops' | 'ai_observer'; statements: Statement[] }[]
}

/** GET /approvals. */
export interface ApprovalPage {
  items: Approval[]
  counts: { pending: number }
  total: number
  next_cursor?: string
}

/** GET /alerts. */
export interface AlertPage {
  items: Alert[]
  counts: AlertCounts
  total: number
  next_cursor?: string
}

export interface AlertQuery {
  state?: string
  severity?: string
  unit?: string
  rule?: string
  cursor?: string
  offset?: number
  limit?: number
}

/** One page by number (SPEC-0010): skip `offset` items, take `limit`. */
export interface PageQuery {
  offset?: number
  limit?: number
}

/** What a batch operation acts on (the union of the selectors). */
export interface BatchTargets {
  ids?: string[]
  group?: string
  tag?: string
  all?: boolean
}
export type BatchAction = 'start' | 'stop' | 'restart'

export type UnitAction = 'start' | 'stop' | 'restart' | 'enable' | 'disable' | 'boot-push' | 'boot-pull'

/** A JSON Schema node as served by the API (with x-ops-* annotations). */
export type JsonSchema = { [key: string]: unknown }

/** A unit document as plain data (form and YAML editor work on this). */
export type UnitDoc = { [key: string]: unknown }

export interface Page<T> {
  items: T[]
  /** Items matching the filters (SPEC-0010). */
  total: number
  next_cursor?: string
}
