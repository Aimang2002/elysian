// The units a plan reaches beyond the ones asked for (SPEC-0005 3.2).
// Both the plan's steps (`added`) and the job's `targets` carry them; the
// step markers say why, so the interface never guesses a name.
import type { Job } from '@/api/types'

/** The last segment of a unit id. */
export function nameOf(id: string): string {
  return id.split('/').pop() ?? id
}

/**
 * The names of the units the plan added for a reason ("dependency" for a
 * start that brings along what it needs, "dependent" for a stop that takes
 * the units depending on the target with it), in plan order without repeats.
 */
export function addedNames(job: Job | null | undefined, why: 'dependency' | 'dependent'): string[] {
  const out: string[] = []
  for (const layer of job?.plan?.layers ?? [])
    for (const step of layer)
      if (step.added === why && step.unit) {
        const n = nameOf(step.unit)
        if (!out.includes(n)) out.push(n)
      }
  return out
}
