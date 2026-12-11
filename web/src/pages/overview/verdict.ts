// The one-sentence verdict of the overview's status card (design guide
// section 6.2): REALM · SERENE, ATTENTION or DEGRADED. Pure, so every
// combination is tested.
import type { Group } from '@/status/present'

export type VerdictKind = 'nominal' | 'attention' | 'degraded'

export interface VerdictInput {
  /** Units per group (see `countGroups`). */
  counts: Record<Group, number>
  /** Sources that cannot be asked right now, with the number of units whose state is therefore unknown. */
  unreachable: ReadonlyArray<{ provider: string; units: number }>
}

export interface Verdict {
  kind: VerdictKind
  /** The monospace eyebrow, never translated: REALM · SERENE. */
  eyebrow: string
  /** Colour of the eyebrow. */
  tone: 'ok' | 'warn'
  /** i18n key of the sentence and its parameters (providers are filled in by the caller). */
  sentence: { key: string; count: number }
}

/**
 * - a source cannot be asked → DEGRADED (it explains why units are unknown;
 *   units that need attention are mentioned in the explanation);
 * - otherwise units need attention → ATTENTION;
 * - otherwise SERENE (all is well): "全部 N 个服务运行正常" counts the units that are fine.
 */
export function verdictOf(v: VerdictInput): Verdict {
  if (v.unreachable.length > 0) {
    return {
      kind: 'degraded',
      eyebrow: 'REALM · DEGRADED',
      tone: 'warn',
      sentence: { key: 'overview.verdict.degraded', count: v.unreachable.reduce((n, p) => n + p.units, 0) },
    }
  }
  if (v.counts.attention > 0) {
    return {
      kind: 'attention',
      eyebrow: 'REALM · ATTENTION',
      tone: 'warn',
      sentence: { key: 'overview.verdict.attention', count: v.counts.attention },
    }
  }
  return {
    kind: 'nominal',
    eyebrow: 'REALM · SERENE',
    tone: 'ok',
    sentence: { key: 'overview.verdict.nominal', count: v.counts.ok },
  }
}
