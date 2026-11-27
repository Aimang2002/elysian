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
  /**
   * How the primary button looks: `solid` (ink) only for a unit that needs
   * attention, `outline` for every other direct action (design guide 8).
   */
  emphasis: 'solid' | 'outline'
}

export interface ActionInput extends PresentInput {
  capabilities: readonly string[]
}

const NONE: ActionChoice = { primary: null, secondary: null, emphasis: 'outline' }

/**
 * Which buttons a unit gets, by its presented state:
 *
 * - should_run → start; should_stop → stop; unhealthy → restart;
 * - flapping → view logs, with restart as the secondary button;
 * - the container is missing (or another reason of its own) → details;
 *   all of these need attention and get a solid primary button;
 * - a paused unit (手动暂停) offers start, as an outline button;
 * - healthy, completed, in progress and unknown units get none: quiet rows
 *   stay quiet. A unit that is not enabled and stopped (未启用) is a normal
 *   state, not a problem: it gets no direct button either; starting it is
 *   in the "more" menu.
 *
 * When the capability behind the choice is missing, the unit page opens
 * instead, so a row in trouble never ends up without a way forward.
 */
export function primaryActions(u: ActionInput): ActionChoice {
  const caps = new Set<string>(u.capabilities)
  const run = (kind: 'start' | 'stop' | 'restart'): ActionKind => (caps.has(kind) ? kind : 'detail')
  const p = present(u)
  const solid = (c: Omit<ActionChoice, 'emphasis'>): ActionChoice => ({ ...c, emphasis: 'solid' })
  switch (p.key) {
    case 'should_run':
      return solid({ primary: run('start'), secondary: null })
    case 'should_stop':
      return solid({ primary: run('stop'), secondary: null })
    case 'unhealthy':
      return solid({ primary: run('restart'), secondary: null })
    case 'flapping':
      return solid({
        primary: caps.has('logs') ? 'logs' : 'detail',
        secondary: caps.has('restart') ? 'restart' : null,
      })
    case 'reason':
      return solid({ primary: 'detail', secondary: null })
    case 'held':
      return caps.has('start') ? { primary: 'start', secondary: null, emphasis: 'outline' } : NONE
    case 'waiting':
      // It starts by itself once its dependency is ready; starting it now
      // brings the dependency along.
      return caps.has('start') ? { primary: 'start', secondary: null, emphasis: 'outline' } : NONE
    default:
      return NONE
  }
}
