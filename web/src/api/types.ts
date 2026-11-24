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
export type JobState = S['JobState']
export type OpsEvent = S['Event']
export type LogLine = S['LogLine']
export type StatsSample = S['StatsSample']
export type Me = S['Me']
export type Principal = S['Principal']
export type Token = S['Token']
export type TokenCreated = S['TokenCreated']
export type TokenCreateRequest = S['TokenCreateRequest']
export type Overview = S['Overview']
export type BootSession = S['BootSession']
export type SpecProblem = S['SpecProblem']
export type ErrorCode = S['ErrorCode']
export type ErrorBody = S['ErrorBody']
export type ExitInfo = S['ExitInfo']

export type UnitAction = 'start' | 'stop' | 'restart'

export interface Page<T> {
  items: T[]
  next_cursor?: string
}
