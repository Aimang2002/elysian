// The count-up shared by the disk columns (SPEC-0023) and the temperature
// gauges (SPEC-0024). When the element is at least 35% in view, every value
// tweens from 0 to its target in 0.9 s (ease-out cubic) and the caller's
// numbers count up with the same progress; once it has left the view
// entirely, all goes back to 0 so the next visit plays it again. After the
// count, new targets only move the shapes (0.6 s) and numbers change at
// once. With reduced motion, or a hidden page, values are simply final.
import { onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'

export const COUNT_MS = 900
export const MOVE_MS = 600
const easeOut = (x: number) => 1 - Math.pow(1 - x, 3)

export type CountPhase = 'waiting' | 'counting' | 'live'

export function useCountUp(root: Ref<HTMLElement | null>, targets: () => Record<string, number>) {
  const phase = ref<CountPhase>('waiting')
  /** The tweened values, by key. */
  const values = ref<Record<string, number>>({})
  /** Counting progress, 0..1. */
  const progress = ref(0)

  let from: Record<string, number> = {}
  let to: Record<string, number> = {}
  let start = 0
  let dur = 0
  let raf = 0

  const reduced = () =>
    typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

  function frame(now: number) {
    const e = easeOut(Math.min(1, (now - start) / dur))
    const next: Record<string, number> = {}
    for (const [k, v] of Object.entries(to)) next[k] = (from[k] ?? 0) + (v - (from[k] ?? 0)) * e
    values.value = next
    if (phase.value === 'counting') progress.value = e
    if (e < 1) {
      raf = requestAnimationFrame(frame)
      return
    }
    raf = 0
    phase.value = 'live'
    progress.value = 1
  }
  function tween(ms: number) {
    cancelAnimationFrame(raf)
    from = { ...values.value }
    to = targets()
    start = performance.now()
    dur = ms
    raf = requestAnimationFrame(frame)
  }
  function settle() {
    cancelAnimationFrame(raf)
    raf = 0
    values.value = targets()
    progress.value = 1
    phase.value = 'live'
  }
  function enter() {
    if (phase.value !== 'waiting') return
    if (reduced() || document.hidden) return settle()
    values.value = {}
    progress.value = 0
    phase.value = 'counting'
    tween(COUNT_MS)
  }
  function leave() {
    cancelAnimationFrame(raf)
    raf = 0
    values.value = {}
    progress.value = 0
    phase.value = 'waiting'
  }

  watch(
    () =>
      Object.entries(targets())
        .map(([k, v]) => `${k}=${v}`)
        .join('|'),
    () => {
      if (phase.value === 'waiting') return
      if (phase.value === 'counting') {
        to = targets() // keep counting, towards the new values
        return
      }
      if (reduced() || document.hidden) return settle()
      tween(MOVE_MS)
    },
  )

  let io: IntersectionObserver | null = null
  const onVisibility = () => {
    if (!document.hidden && phase.value === 'counting') settle()
  }
  onMounted(() => {
    if (typeof IntersectionObserver === 'undefined' || !root.value) return settle()
    io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          if (e.isIntersecting && e.intersectionRatio >= 0.35) enter()
          else if (!e.isIntersecting) leave()
        }
      },
      { threshold: [0, 0.35] },
    )
    io.observe(root.value)
    document.addEventListener('visibilitychange', onVisibility)
  })
  onBeforeUnmount(() => {
    io?.disconnect()
    cancelAnimationFrame(raf)
    document.removeEventListener('visibilitychange', onVisibility)
  })

  /** The shape's value for key: tweened, else 0 before the count and the target after. */
  const shapeOf = (key: string, target: number) => values.value[key] ?? (phase.value === 'live' ? target : 0)
  /** A number as shown: 0 before the count, counting up with it, then itself. */
  const counted = (v: number) =>
    phase.value === 'waiting' ? 0 : phase.value === 'counting' ? v * progress.value : v

  return { phase, shapeOf, counted }
}
