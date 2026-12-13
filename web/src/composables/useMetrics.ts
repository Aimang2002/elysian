import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

import { REFRESH_MS, useMetricsStore } from '@/stores/metrics'
import { CHART_RANGES, type ChartRange } from '@/ui/chart'
import { cpuOf, intervalSeconds, latest, memoryMB, toSeries } from '@/utils/metrics'

const KEY = 'ops.metricRange'

/** The range the charts show, remembered in this browser (default 1 hour). */
export function useMetricRange(): Ref<ChartRange> {
  let initial: ChartRange = '1h'
  try {
    const v = localStorage.getItem(KEY) as ChartRange | null
    if (v && CHART_RANGES.includes(v)) initial = v
  } catch {
    // storage unavailable
  }
  const range = ref<ChartRange>(initial)
  watch(range, (v) => {
    try {
      localStorage.setItem(KEY, v)
    } catch {
      // The choice still applies for this page view.
    }
  })
  return range
}

/**
 * The CPU and memory series of a unit for a range. Shows what was loaded
 * for that range before at once, loads it again and refreshes it while the
 * page is visible (REFRESH_MS; a hidden page waits and refreshes when it is
 * shown again). Stops when the component goes away.
 */
export function useMetrics(unitId: () => string, range: Ref<ChartRange>, supported: () => boolean) {
  const store = useMetricsStore()
  let timer: ReturnType<typeof setInterval> | null = null

  const visible = () => typeof document === 'undefined' || !document.hidden
  const refresh = () => {
    if (supported() && visible()) void store.load(unitId(), range.value)
  }
  function stop(): void {
    if (timer) clearInterval(timer)
    timer = null
  }
  function start(): void {
    stop()
    if (!supported()) return
    void store.load(unitId(), range.value)
    timer = setInterval(refresh, REFRESH_MS[range.value])
  }
  const onVisibility = () => {
    if (visible()) refresh()
  }
  watch([unitId, range, supported], start, { immediate: true })
  document.addEventListener('visibilitychange', onVisibility)
  onBeforeUnmount(() => {
    stop()
    document.removeEventListener('visibilitychange', onVisibility)
  })

  const entry = computed(() => store.entry(unitId(), range.value))
  const step = computed(() => intervalSeconds(entry.value.interval))
  const cpu = computed(() => toSeries(entry.value.samples, step.value, cpuOf, entry.value.minutesUntil))
  const memory = computed(() => toSeries(entry.value.samples, step.value, memoryMB, entry.value.minutesUntil))
  return {
    entry,
    cpu,
    memory,
    cpuNow: computed(() => latest(cpu.value, step.value)),
    memoryNow: computed(() => latest(memory.value, step.value)),
    step,
  }
}
