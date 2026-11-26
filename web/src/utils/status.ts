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
  WarningOutline,
} from '@vicons/ionicons5'

import type { Health, Phase, Sync, UnitStatus } from '@/api/types'

/** Visual tone; always paired with an icon and a text label. */
export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'muted'

/**
 * The state a unit is shown in: its sync, except that a drifted unit that
 * runs although it should not is "should_stop" (never "应开未开").
 */
export type StateKey = Sync | 'should_stop'

export const syncLook: Record<StateKey, { icon: Component; tone: Tone }> = {
  ok: { icon: CheckmarkCircle, tone: 'ok' },
  converging: { icon: RefreshCircle, tone: 'info' },
  drifted: { icon: AlertCircle, tone: 'danger' },
  held: { icon: PauseCircle, tone: 'warn' },
  should_stop: { icon: WarningOutline, tone: 'warn' },
  unknown: { icon: HelpCircleOutline, tone: 'muted' },
}

export function stateOf(s: Pick<UnitStatus, 'sync' | 'drift'>): StateKey {
  if (s.sync === 'drifted' && s.drift === 'should_stop') return 'should_stop'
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
