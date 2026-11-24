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

import type { Health, Phase, Sync } from '@/api/types'

/** Visual tone; always paired with an icon and a text label. */
export type Tone = 'ok' | 'info' | 'warn' | 'danger' | 'muted'

export const syncLook: Record<Sync, { icon: Component; tone: Tone }> = {
  ok: { icon: CheckmarkCircle, tone: 'ok' },
  converging: { icon: RefreshCircle, tone: 'info' },
  drifted: { icon: AlertCircle, tone: 'danger' },
  held: { icon: PauseCircle, tone: 'warn' },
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
