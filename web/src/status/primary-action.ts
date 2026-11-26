// The one action offered first for a unit (design guide section 8), shared
// by the overview, the list and the detail page. It only ever offers what
// the unit's capabilities allow; navigation (logs, details) is always
// available.
import { present, type PresentInput } from './present'

/** `start`, `stop`, `restart` run a job; `logs` and `detail` open the unit's page. */
export type ActionKind = 'start' | 'stop' | 'restart' | 'logs' | 'detail'

export interface ActionChoice {
  primary: ActionKind | null
  /** At most one more button; everything else goes into the "more" menu. */
  secondary: ActionKind | null
}

export interface ActionInput extends PresentInput {
  capabilities: readonly string[]
}

const NONE: ActionChoice = { primary: null, secondary: null }

/**
 * Which buttons a unit gets, by its presented state:
 *
 * - should_run → start; should_stop → stop; unhealthy → restart;
 * - flapping → view logs, with restart as the secondary button;
 * - the container is missing (or another reason of its own) → details;
 * - healthy, completed, in progress and unknown units get none: quiet rows
 *   stay quiet. A paused or not-enabled unit offers start, for the places
 *   (list, detail) that show an action for every row.
 *
 * When the capability behind the choice is missing, the unit page opens
 * instead, so a row in trouble never ends up without a way forward.
 */
export function primaryActions(u: ActionInput): ActionChoice {
  const caps = new Set<string>(u.capabilities)
  const run = (kind: 'start' | 'stop' | 'restart'): ActionKind => (caps.has(kind) ? kind : 'detail')
  switch (present(u).key) {
    case 'should_run':
      return { primary: run('start'), secondary: null }
    case 'should_stop':
      return { primary: run('stop'), secondary: null }
    case 'unhealthy':
      return { primary: run('restart'), secondary: null }
    case 'flapping':
      return {
        primary: caps.has('logs') ? 'logs' : 'detail',
        secondary: caps.has('restart') ? 'restart' : null,
      }
    case 'reason':
      return { primary: 'detail', secondary: null }
    case 'held':
    case 'disabled':
      return caps.has('start') ? { primary: 'start', secondary: null } : NONE
    default:
      return NONE
  }
}
