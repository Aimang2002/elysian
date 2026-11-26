import type { Component } from 'vue'
import {
  AlertCircle,
  CheckmarkCircle,
  EllipseOutline,
  HelpCircleOutline,
  HourglassOutline,
  PauseCircle,
  RefreshCircle,
  RemoveCircleOutline,
  RepeatOutline,
  WarningOutline,
} from '@vicons/ionicons5'

import type { Health, Phase, Sync, UnitStatus } from '@/api/types'

/** Visual tone; always paired with an icon and a text label. */
export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'muted'

/**
 * The state a unit is shown in (spec 0003, second batch), by priority:
 * unknown, drifted ("应开未开") or should_stop ("不该运行却在运行"),
 * flapping (never the green "正常"), converging / held, ok.
 */
export type StateKey = Sync | 'should_stop' | 'flapping'

export const syncLook: Record<StateKey, { icon: Component; tone: Tone }> = {
  ok: { icon: CheckmarkCircle, tone: 'ok' },
  converging: { icon: RefreshCircle, tone: 'info' },
  drifted: { icon: AlertCircle, tone: 'danger' },
  held: { icon: PauseCircle, tone: 'warn' },
  should_stop: { icon: WarningOutline, tone: 'warn' },
  unknown: { icon: HelpCircleOutline, tone: 'muted' },
  flapping: { icon: RepeatOutline, tone: 'warn' },
}

export function stateOf(s: Pick<UnitStatus, 'sync' | 'drift' | 'flapping'>): StateKey {
  if (s.sync === 'unknown') return 'unknown'
  if (s.sync === 'drifted') return s.drift === 'should_stop' ? 'should_stop' : 'drifted'
  if (s.flapping) return 'flapping'
  return s.sync
}

export const phaseTone: Record<Phase, Tone> = {
  unknown: 'muted',
  stopped: 'muted',
  starting: 'info',
  running: 'ok',
  stopping: 'info',
  backoff: 'warn',
  exited: 'muted',
  failed: 'danger',
}

export const healthLook: Record<Health, { icon: Component; tone: Tone }> = {
  disabled: { icon: RemoveCircleOutline, tone: 'muted' },
  unknown: { icon: HelpCircleOutline, tone: 'muted' },
  starting: { icon: HourglassOutline, tone: 'info' },
  healthy: { icon: EllipseOutline, tone: 'ok' },
  unhealthy: { icon: WarningOutline, tone: 'danger' },
}
