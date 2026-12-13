// EventStream wraps EventSource for /api/v1/events/stream: it tracks the
// last event id, reconnects with backoff (resuming via last_event_id so the
// server replays what was missed), and reports stream.reset so the caller
// can resynchronise. Reconnection is handled here, not by the browser, so
// the behaviour is deterministic and testable.
import type { OpsEvent } from '@/api/types'

export const EVENT_TYPES = [
  'unit.phase_changed',
  'unit.health_changed',
  'unit.sync_changed',
  'unit.spec_changed',
  'unit.status_changed',
  'spec.invalid',
  'spec.problems_changed',
  'job.started',
  'job.finished',
  'job.updated',
  'boot.started',
  'boot.updated',
  'boot.settled',
  'groups.changed',
  'auth.login',
  'auth.failed',
  'discovered.changed',
  'alert.pending',
  'alert.fired',
  'alert.acknowledged',
  'alert.resolved',
  'alert.suppressed',
  'notify.failed',
  'approval.created',
  'approval.updated',
  'automation.changed',
] as const

export const RESET_EVENT = 'stream.reset'

export type StreamStatus = 'idle' | 'connecting' | 'live' | 'reconnecting'

/** The subset of EventSource used here (tests provide a fake). */
export interface EventSourceLike {
  onopen: ((ev: Event) => void) | null
  onerror: ((ev: Event) => void) | null
  addEventListener(type: string, listener: (ev: MessageEvent<string>) => void): void
  close(): void
}

export type EventSourceFactory = (url: string) => EventSourceLike

export interface Timers {
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(handle: unknown): void
}

export interface EventStreamOptions {
  /** Base URL, for example /api/v1/events/stream. */
  url: string
  onEvent: (ev: OpsEvent) => void
  /** The server dropped us for being too slow: resynchronise state. */
  onReset: () => void
  onStatus: (s: StreamStatus) => void
  /** Called when a connection opens; reconnected is false the first time. */
  onOpen?: (reconnected: boolean) => void
  factory?: EventSourceFactory
  /** Delays between reconnect attempts in ms; the last one repeats. */
  backoff?: number[]
  /** The event types to listen to (default EVENT_TYPES); a stream of transient types (host.sample) names them here and in its URL. */
  types?: readonly string[]
  timers?: Timers
  /** Asked after a connection fails: false (the session has ended) stops the stream instead of retrying. */
  check?: () => Promise<boolean>
}

const defaultTimers: Timers = {
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (h) => globalThis.clearTimeout(h as ReturnType<typeof setTimeout>),
}

export class EventStream {
  private readonly opts: Required<Omit<EventStreamOptions, 'onOpen' | 'types' | 'check'>> &
    Pick<EventStreamOptions, 'onOpen' | 'types' | 'check'>
  private source: EventSourceLike | null = null
  private timer: unknown = null
  private attempt = 0
  private opened = false
  private stopped = true
  private status: StreamStatus = 'idle'
  lastEventId = 0

  constructor(opts: EventStreamOptions) {
    // Fill each optional field individually: an explicit `undefined`
    // passed by a caller must not replace a default.
    this.opts = {
      ...opts,
      factory: opts.factory ?? ((url) => new EventSource(url) as unknown as EventSourceLike),
      backoff: opts.backoff && opts.backoff.length > 0 ? opts.backoff : [1000, 2000, 5000, 10000],
      timers: opts.timers ?? defaultTimers,
    }
  }

  start(): void {
    if (!this.stopped) return
    this.stopped = false
    this.open()
  }

  stop(): void {
    this.stopped = true
    this.closeSource()
    if (this.timer !== null) {
      this.opts.timers.clearTimeout(this.timer)
      this.timer = null
    }
    this.setStatus('idle')
  }

  get currentStatus(): StreamStatus {
    return this.status
  }

  private setStatus(s: StreamStatus): void {
    if (s !== this.status) {
      this.status = s
      this.opts.onStatus(s)
    }
  }

  private url(): string {
    if (this.lastEventId <= 0) return this.opts.url
    const sep = this.opts.url.includes('?') ? '&' : '?'
    return `${this.opts.url}${sep}last_event_id=${this.lastEventId}`
  }

  private open(): void {
    this.setStatus(this.opened ? 'reconnecting' : 'connecting')
    const src = this.opts.factory(this.url())
    this.source = src
    src.onopen = () => {
      if (this.source !== src) return
      const reconnected = this.opened
      this.opened = true
      this.attempt = 0
      this.setStatus('live')
      this.opts.onOpen?.(reconnected)
    }
    src.onerror = () => {
      if (this.source !== src) return
      const check = this.opts.check
      if (!check) {
        this.scheduleReconnect()
        return
      }
      // EventSource hides the status of a failed connection, so a 401
      // looks like an outage: ask the session before retrying.
      this.closeSource()
      this.setStatus('reconnecting')
      void check().then(
        (ok) => {
          if (this.stopped || this.source !== null || this.timer !== null) return
          if (ok) this.scheduleReconnect()
          else this.stop()
        },
        () => {
          if (!this.stopped && this.source === null && this.timer === null) this.scheduleReconnect()
        },
      )
    }
    const handle = (ev: MessageEvent<string>) => {
      if (this.source !== src) return
      let parsed: OpsEvent
      try {
        parsed = JSON.parse(ev.data) as OpsEvent
      } catch {
        return
      }
      if (typeof parsed.id === 'number' && parsed.id > this.lastEventId) {
        this.lastEventId = parsed.id
      }
      this.opts.onEvent(parsed)
    }
    for (const t of this.opts.types ?? EVENT_TYPES) src.addEventListener(t, handle)
    src.addEventListener(RESET_EVENT, () => {
      if (this.source !== src) return
      this.closeSource()
      this.opts.onReset()
      if (!this.stopped) this.open()
    })
  }

  private closeSource(): void {
    if (this.source) {
      const s = this.source
      this.source = null
      s.close()
    }
  }

  private scheduleReconnect(): void {
    this.closeSource()
    if (this.stopped) return
    this.setStatus('reconnecting')
    const delays = this.opts.backoff
    const delay = delays[Math.min(this.attempt, delays.length - 1)] ?? 1000
    this.attempt++
    this.timer = this.opts.timers.setTimeout(() => {
      this.timer = null
      if (!this.stopped) this.open()
    }, delay)
  }
}
