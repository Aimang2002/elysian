// How a unit's state is shown (design guide section 5). Every page derives
// colour, label and the "needs attention" grouping from this one function,
// so a state never looks different in two places.
//
// The inputs are the backend's independent facts: sync, drift, flapping,
// phase, health, reason_code, provider_unavailable (and whether the unit is
// enabled). Nothing here looks at the provider type.
import type { Component } from 'vue'
import {
  EllipseOutline,
  HelpCircleOutline,
  HourglassOutline,
  RemoveCircleOutline,
  WarningOutline,
} from '@vicons/ionicons5'

import type { Health, Phase, UnitStatus, UnitView } from '@/api/types'

/** The six status colours of the design (tokens: --ok, --warn, --danger, --busy, --muted, --unknown). */
export type Tone = 'ok' | 'warn' | 'danger' | 'busy' | 'muted' | 'unknown'

/** The state a unit is shown in. Each key has its own label (`present.label.<key>`). */
export type PresentKey =
  | 'ok'
  | 'completed'
  | 'disabled'
  | 'should_run'
  | 'should_stop'
  | 'flapping'
  | 'unhealthy'
  | 'reason'
  | 'starting'
  | 'stopping'
  | 'retrying'
  | 'held'
  | 'unknown'

/**
 * Where the state counts: the five groups of the overview readouts and of
 * the list filter. `ok` is "运行正常" (also completed and not-enabled units),
 * `attention` is "需要处理".
 */
export type Group = 'ok' | 'attention' | 'busy' | 'held' | 'unknown'

export const groups: readonly Group[] = ['ok', 'attention', 'busy', 'held', 'unknown']

export interface Presentation {
  key: PresentKey
  tone: Tone
  group: Group
  /** i18n key of the short state label. */
  label: string
  /** i18n key of the longer explanation (tooltips). */
  hint: string
  /** 0 danger, 1 warn, 2 anything else; attention lists sort by it. */
  severity: 0 | 1 | 2
  /** The reason code behind a `reason` presentation. */
  reasonCode?: string
}

/** What `present` reads: a unit view, or just the parts of it that matter. */
export interface PresentInput {
  status: Pick<
    UnitStatus,
    'sync' | 'phase' | 'health' | 'drift' | 'flapping' | 'reason_code' | 'provider_unavailable' | 'completed'
  >
  unit?: { spec: Pick<UnitView['unit']['spec'], 'enabled'> }
}

/**
 * Reason codes that, on their own, make a unit an attention item with a
 * label of their own ("容器不存在"). Other codes only explain a state that is
 * already labelled.
 */
const reasonLabelled = new Set(['container_missing'])
/** Reason codes with a short label (present.reason.<code>) when the sync is unknown for a known cause. */
const reasonKnown = new Set(['container_missing', 'container_paused', 'oom_killed', 'start_failed'])

const phaseActive = (p: UnitStatus['phase']): boolean =>
  p === 'running' || p === 'starting' || p === 'stopping' || p === 'backoff'

function make(key: PresentKey, tone: Tone, group: Group, reasonCode?: string): Presentation {
  const label = key === 'reason' ? `present.reason.${reasonCode}` : `present.label.${key}`
  return {
    key,
    tone,
    group,
    label,
    hint: key === 'reason' ? `present.reason.${reasonCode}` : `present.hint.${key}`,
    severity: tone === 'danger' ? 0 : tone === 'warn' ? 1 : 2,
    ...(reasonCode ? { reasonCode } : {}),
  }
}

/** Presents a unit's state; the rules are the table in design guide section 5, top to bottom. */
export function present(u: PresentInput): Presentation {
  const s = u.status
  const code = s.reason_code

  // The source cannot be asked: the state is not known. A known cause (the
  // container does not exist) is a problem of its own, not "unknown".
  if (s.sync === 'unknown') {
    if (!s.provider_unavailable && code && reasonKnown.has(code))
      return make('reason', 'danger', 'attention', code)
    return make('unknown', 'unknown', 'unknown')
  }

  if (s.sync === 'drifted') {
    if (s.drift === 'should_stop') return make('should_stop', 'warn', 'attention')
    if (code && reasonLabelled.has(code)) return make('reason', 'danger', 'attention', code)
    if (s.phase === 'running' && s.health === 'unhealthy') return make('unhealthy', 'danger', 'attention')
    return make('should_run', 'danger', 'attention')
  }

  // A crash loop is never "正常", whatever phase it is in between two crashes.
  if (s.flapping) return make('flapping', 'warn', 'attention')

  if (s.sync === 'converging') {
    if (s.phase === 'stopping') return make('stopping', 'busy', 'busy')
    if (s.phase === 'backoff') return make('retrying', 'busy', 'busy')
    return make('starting', 'busy', 'busy')
  }

  if (s.sync === 'held') return make('held', 'muted', 'held')

  // sync ok
  if (s.phase === 'exited' && s.completed) return make('completed', 'ok', 'ok')
  if (u.unit?.spec.enabled === false && !phaseActive(s.phase)) return make('disabled', 'muted', 'ok')
  return make('ok', 'ok', 'ok')
}

/** Orders attention items: danger before warn; the most recent first (ms since epoch, larger first). */
export function compareAttention(
  a: { presentation: Presentation; at: number },
  b: { presentation: Presentation; at: number },
): number {
  return a.presentation.severity - b.presentation.severity || b.at - a.at
}

/**
 * When the unit's current trouble most likely began, as milliseconds since
 * the epoch: its last exit, else its last start, else the last observation.
 */
export function occurredAt(s: Pick<UnitStatus, 'exit' | 'started_at' | 'observed_at'>): number {
  const t = s.exit?.at ?? s.started_at ?? s.observed_at
  const ms = t ? Date.parse(t) : NaN
  return Number.isNaN(ms) ? 0 : ms
}

/** Units grouped by where they count, in the order of the overview readouts. */
export function countGroups(units: readonly PresentInput[]): Record<Group, number> & { total: number } {
  const c = { ok: 0, attention: 0, busy: 0, held: 0, unknown: 0, total: 0 }
  for (const u of units) {
    c[present(u).group]++
    c.total++
  }
  return c
}

/** Colour of a process phase, for the secondary status line (phase and health as text). */
export const phaseTone: Record<Phase, Tone> = {
  unknown: 'muted',
  stopped: 'muted',
  starting: 'busy',
  running: 'ok',
  stopping: 'busy',
  backoff: 'warn',
  exited: 'muted',
  failed: 'danger',
}

/** Icon and colour of a health result, for the secondary status line. */
export const healthLook: Record<Health, { icon: Component; tone: Tone }> = {
  disabled: { icon: RemoveCircleOutline, tone: 'muted' },
  unknown: { icon: HelpCircleOutline, tone: 'muted' },
  starting: { icon: HourglassOutline, tone: 'busy' },
  healthy: { icon: EllipseOutline, tone: 'ok' },
  unhealthy: { icon: WarningOutline, tone: 'danger' },
}
