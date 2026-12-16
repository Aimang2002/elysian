<script setup lang="ts">
// 10 资源 (SPEC-0008 3.5): the machine the panel runs on. From top to
// bottom: CPU, memory, GPUs, disks, network, temperatures and power, and
// the managed services by usage. The range applies to every curve; the
// 1-hour curves move with host.sample while the page is open. The refresh
// rate (SPEC-0009, 100 ms to 1 minute, this browser's choice) sets how
// often the current values change and how the live range (the last 2
// minutes) is drawn. A sticky bar of section tabs jumps to each card and
// follows the scroll (SPEC-0018).
import { NInputNumber } from 'naive-ui'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'

import { api } from '@/api/client'
import StateView from '@/components/StateView.vue'
import { unitRoute } from '@/router'
import { navCrumb } from '@/shell/nav'
import { useHostStore, type TopBy } from '@/stores/host'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import HostChart from '@/ui/HostChart.vue'
import DiskColumns from '@/ui/DiskColumns.vue'
import RingChart from '@/ui/RingChart.vue'
import Notice from '@/ui/Notice.vue'
import PageHead from '@/ui/PageHead.vue'
import Sparkline from '@/ui/Sparkline.vue'
import TempGauges, { type TempGauge } from '@/ui/TempGauges.vue'
import { formatPoint, formatSpan } from '@/utils/format'
import {
  HOST_RANGES,
  MAX_RATE,
  MIN_RATE,
  buckets,
  formatBytes,
  formatValue,
  labelsOf,
  lastOutage,
  maxOf,
  maxSince,
  memoryStack,
  num,
  rateFromSeconds,
  rateText,
  valuesOf,
  type HostRange,
} from '@/utils/host'

import GpuCard from './resources/GpuCard.vue'

const { t, te } = useI18n()
const route = useRoute()
const host = useHostStore()

let stop: (() => void) | null = null
const disk = reactive({ warning: 90, critical: 95 })
const gpuHeat = reactive({ warning: 85, critical: 92 })
onMounted(() => {
  stop = host.watch('page')
  // The disk columns change colour at the disk_usage thresholds.
  void api
    .listAlertRules()
    .then((r) => {
      const p = r.items.find((x) => x.name === 'disk_usage')?.params ?? {}
      if (typeof p.warning_percent === 'number') disk.warning = p.warning_percent
      if (typeof p.critical_percent === 'number') disk.critical = p.critical_percent
      // The GPU gauges' bands are the gpu_overheat levels (SPEC-0024).
      const g = r.items.find((x) => x.name === 'gpu_overheat')?.params ?? {}
      if (typeof g.warning_celsius === 'number') gpuHeat.warning = g.warning_celsius
      if (typeof g.critical_celsius === 'number') gpuHeat.critical = g.critical_celsius
    })
    .catch(() => {})
})
onBeforeUnmount(() => stop?.())

/** The snapshot with the latest sample's values: readouts follow the refresh rate. */
const snap = computed(() => host.current)
const r = computed(() => host.series)
const times = computed(() => r.value?.times ?? [])
const range = computed(() => host.range)
const rangeText = (x: HostRange) => t(`resources.range.${x}`)
const aria = (what: string) => t('resources.aria', { what, range: rangeText(range.value) })

// --- refresh rate (SPEC-0009) ----------------------------------------------------
// The owner types it in seconds (0.1–60); it applies on Enter or when the field loses focus.
const rateSeconds = computed(() => host.rate / 1000)
const setRateSeconds = (v: number | null) => {
  const ms = rateFromSeconds(v)
  if (ms !== null) host.setRate(ms)
}
/** The fast rates say about how much they keep sending. */
const bandwidthHint = computed(() =>
  host.rate < 500 && host.bandwidth !== null
    ? t('resources.rate.bandwidth', { v: formatBytes(host.bandwidth) })
    : '',
)
const netNow = (iface: string) => snap.value?.network.find((n) => n.interface === iface)

/** Rates are absent until the second sample: "采集中", never 0. */
const collecting = computed(() => !!snap.value?.cpu && snap.value.cpu.total_percent === undefined)
const emptyText = computed(() => (collecting.value ? t('resources.collecting') : t('chart.noData')))
const nowPct = (v: number | undefined) =>
  v === undefined ? t('resources.collecting') : formatValue(v, 'percent')

// Scroll to the section the overview linked to, once there is something.
watch(
  () => host.loaded,
  async (ok) => {
    if (!ok || !route.hash) return
    await nextTick()
    document.querySelector(route.hash)?.scrollIntoView({ block: 'start' })
  },
  { immediate: true },
)

// --- CPU -------------------------------------------------------------------------
const cpuLines = computed(() => [
  { key: 'user', label: t('resources.cpu.user'), values: valuesOf(r.value, 'cpu.user'), color: 1 as const },
  {
    key: 'system',
    label: t('resources.cpu.system'),
    values: valuesOf(r.value, 'cpu.system'),
    color: 2 as const,
  },
  {
    key: 'iowait',
    label: t('resources.cpu.iowait'),
    values: valuesOf(r.value, 'cpu.iowait'),
    color: 3 as const,
  },
])
const cores = computed(() =>
  labelsOf(r.value, 'cpu.core').map((c) => ({
    id: c,
    values: buckets(valuesOf(r.value, `cpu.core{${c}}`), 60),
    now: snap.value?.cpu?.per_core_percent?.[Number(c)],
  })),
)
// One core drawn alone in the big chart (SPEC-0017); the same core again restores it.
const core = ref<string | null>(null)
const toggleCore = (id: string) => (core.value = core.value === id ? null : id)
watch(cores, (list) => {
  if (core.value !== null && !list.some((c) => c.id === core.value)) core.value = null
})
const cpuChart = computed(() =>
  core.value === null
    ? { lines: cpuLines.value, stacked: true }
    : {
        lines: [
          {
            key: `core-${core.value}`,
            label: t('resources.cpu.core', { n: core.value }),
            values: valuesOf(r.value, `cpu.core{${core.value}}`),
            color: 1 as const,
          },
        ],
        stacked: false,
      },
)

// --- memory --------------------------------------------------------------------------
const memLines = computed(() => {
  const s = memoryStack(
    valuesOf(r.value, 'mem.used'),
    valuesOf(r.value, 'mem.cached'),
    valuesOf(r.value, 'mem.available'),
  )
  return [
    { key: 'used', label: t('resources.memory.used'), values: s.used, color: 1 as const },
    { key: 'cache', label: t('resources.memory.cache'), values: s.cache, color: 2 as const },
    { key: 'free', label: t('resources.memory.free'), values: s.free, color: 4 as const },
    {
      key: 'total',
      label: t('resources.memory.total'),
      values: valuesOf(r.value, 'mem.total'),
      color: 'ref' as const,
    },
  ]
})
/** Swap used as a percentage of the swap space (0-100). */
const swapPct = computed(() => {
  const m = snap.value?.memory
  if (!m || !m.swap_total_bytes) return 0
  return Math.min(100, Math.max(0, (m.swap_used_bytes / m.swap_total_bytes) * 100))
})

// --- disks ---------------------------------------------------------------------------
const ioDisks = computed(() => labelsOf(r.value, 'diskio.read'))
const ifaces = computed(() => labelsOf(r.value, 'net.rx'))

// --- temperatures and power ----------------------------------------------------------
const hist = computed(() => host.history)
/** The kind of a hwmon sensor, by its name: it gives the gauge's name and order (SPEC-0024). */
type TempKind = 'cpu' | 'board' | 'ssd' | 'disk' | 'gpu' | 'wifi' | 'chipset' | 'other'
const KIND_ORDER: TempKind[] = ['cpu', 'board', 'ssd', 'disk', 'gpu']
function tempKind(sensor: string): TempKind {
  if (['coretemp', 'k10temp', 'zenpower'].includes(sensor)) return 'cpu'
  if (sensor === 'acpitz') return 'board'
  if (sensor === 'nvme') return 'ssd'
  if (sensor === 'drivetemp') return 'disk'
  if (/^(iwlwifi|ath|mt7)/.test(sensor)) return 'wifi'
  if (sensor.startsWith('pch_')) return 'chipset'
  return 'other'
}
const peakOf = (key: string) => maxSince(hist.value?.times ?? [], maxOf(hist.value, key), 86400)
/** One gauge per sensor and per GPU with a temperature, in order: CPU, board, SSDs, disks, GPUs, the rest by name. */
const gauges = computed<Array<TempGauge & { kind: TempKind }>>(() => {
  const s = snap.value
  const out: Array<TempGauge & { kind: TempKind }> = (s?.temperatures ?? []).map((x) => {
    const kind = tempKind(x.sensor)
    const dev = [x.device, x.model].filter(Boolean).join(' · ')
    return {
      kind,
      id: x.id,
      name: kind === 'other' ? x.sensor : t(`resources.temp.${kind}`),
      sub: kind === 'ssd' || kind === 'disk' ? dev || x.sensor : kind === 'other' ? undefined : x.sensor,
      celsius: x.celsius,
      peak: peakOf(`temp{${x.id}}`),
      warning: x.warning_celsius,
      critical: x.critical_celsius,
    }
  })
  for (const g of s?.gpus ?? []) {
    if (g.state !== 'ok' || g.temperature_celsius === undefined) continue
    out.push({
      kind: 'gpu',
      id: `gpu:${g.id}`,
      name: t('resources.temp.gpu'),
      sub: g.name,
      celsius: g.temperature_celsius,
      peak: peakOf(`gpu.temp{${g.id}}`),
      warning: gpuHeat.warning,
      critical: gpuHeat.critical,
    })
  }
  const rank = (k: TempKind) => (KIND_ORDER.includes(k) ? KIND_ORDER.indexOf(k) : KIND_ORDER.length)
  out.sort((a, b) => rank(a.kind) - rank(b.kind) || a.name.localeCompare(b.name) || a.id.localeCompare(b.id))
  // Two of a kind are numbered: 固态盘 1, 固态盘 2.
  for (const k of ['ssd', 'disk', 'gpu'] as const) {
    const same = out.filter((x) => x.kind === k)
    if (same.length > 1) same.forEach((x, i) => (x.name = t(`resources.temp.${k}N`, { n: i + 1 })))
  }
  return out
})
const outage = computed(() => {
  const h = hist.value
  if (!h) return null
  return lastOutage(h.times, valuesOf(h, 'power.ac'))
})
const batteryStatus = (s: string) =>
  te(`resources.power.status.${s}`) ? t(`resources.power.status.${s}`) : s

// --- top -------------------------------------------------------------------------------
const topCols: TopBy[] = ['cpu', 'mem', 'gpu_mem']
/** CPU in cores: two decimals below one core, so light services do not all read 0. */
const topValue = (by: TopBy, v: number) =>
  by === 'cpu'
    ? t('resources.top.cores', { v: v < 100 ? (v / 100).toFixed(2) : num(v / 100) })
    : formatBytes(v)
// A ranking is bars (SPEC-0022 补充): each bar is relative to the column's leader,
// "other" is text only; the share of the host the managed units take sits by the title.
const tops = computed(() =>
  topCols
    .filter((by) => by !== 'gpu_mem' || snap.value?.gpu_detected)
    .map((by) => {
      const top = host.tops[by]
      const max = Math.max(0, ...(top?.items ?? []).map((it) => it.value))
      const share =
        top && top.total !== undefined && top.total > 0
          ? Math.round(((top.total - top.other) / top.total) * 100)
          : null
      return { by, top, max, share }
    }),
)

// --- memory ring (SPEC-0022): the same three parts as the stacked chart ---------------
const memRing = computed(() => {
  const m = snap.value?.memory
  if (!m || !m.total_bytes) return null
  const s = memoryStack([m.used_bytes], [m.cached_bytes ?? 0], [m.available_bytes])
  const part = (key: string, label: string, v: number | null | undefined, color: string) => ({
    key,
    label,
    value: v ?? 0,
    color,
    text: formatBytes(v ?? 0),
  })
  return [
    part('used', t('resources.memory.used'), s.used[0], 'var(--series-1)'),
    part('cache', t('resources.memory.cache'), s.cache[0], 'var(--series-2)'),
    part('free', t('resources.memory.free'), s.free[0], 'var(--series-4)'),
  ]
})

const sampler = computed(() => snap.value?.sampler)

// --- section bar (SPEC-0018) -----------------------------------------------------------
const SECTIONS = [
  { id: 'cpu', code: 'CPU' },
  { id: 'memory', code: 'MEM' },
  { id: 'gpu', code: 'GPU' },
  { id: 'disk', code: 'DISK' },
  { id: 'network', code: 'NET' },
  { id: 'power', code: 'TEMP' },
  { id: 'top', code: 'TOP' },
] as const
const toc = computed(() =>
  SECTIONS.map((x) => {
    const name = t(`resources.section.${x.id}`)
    return { ...x, name, same: name === x.code }
  }),
)
const tocEl = ref<HTMLElement | null>(null)
const current = ref<string>(SECTIONS[0].id)
let frame = 0
/** The current section: the last card whose top has passed the bar; the last one at the bottom. */
function spy(): void {
  frame = 0
  const bar = tocEl.value
  if (!bar) return
  // Below the gap a jumped-to card stops at (scroll-margin-top), with room to spare.
  const line = bar.getBoundingClientRect().bottom + 48
  let cur: string = SECTIONS[0].id
  for (const x of SECTIONS) {
    const el = document.getElementById(x.id)
    if (el && el.getBoundingClientRect().top <= line) cur = x.id
  }
  const doc = document.documentElement
  if (window.scrollY > 0 && window.innerHeight + window.scrollY >= doc.scrollHeight - 4) {
    cur = SECTIONS[SECTIONS.length - 1]!.id
  }
  current.value = cur
}
// After a tab is pressed the page scrolls on its own: the pressed tab stays
// current until that scroll stops, so the mark neither runs through the
// sections in between nor moves off a short last section the page cannot
// bring to the top. Scrolling by hand marks sections again.
let held = false
let release = 0
const hold = () => {
  window.clearTimeout(release)
  release = window.setTimeout(() => (held = false), 150)
}
const onScroll = () => {
  if (held) return hold()
  if (!frame) frame = requestAnimationFrame(spy)
}
onMounted(() => window.addEventListener('scroll', onScroll, { passive: true }))
onBeforeUnmount(() => {
  window.removeEventListener('scroll', onScroll)
  if (frame) cancelAnimationFrame(frame)
  window.clearTimeout(release)
})
function go(id: string): void {
  const el = document.getElementById(id)
  if (!el) return
  const still = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  held = true
  hold()
  current.value = id
  el.scrollIntoView({ behavior: still ? 'auto' : 'smooth', block: 'start' })
}
// On a phone the bar scrolls sideways: keep the current tab in view.
watch(current, async (id) => {
  await nextTick()
  const bar = tocEl.value
  const tab = bar?.querySelector<HTMLElement>(`[data-toc="${id}"]`)
  if (!bar || !tab) return
  const left = tab.offsetLeft
  const right = left + tab.offsetWidth
  if (left < bar.scrollLeft || right > bar.scrollLeft + bar.clientWidth) {
    bar.scrollTo?.({ left: Math.max(0, left - 8), behavior: 'smooth' })
  }
})
</script>

<template>
  <div class="resources">
    <PageHead :crumb="navCrumb(t, 'resources')" :title="t('resources.title')">
      <template #summary>
        <span v-if="snap?.time" class="summary" data-host-summary>{{
          t('resources.sampled', {
            time: formatPoint(snap.time, t),
            interval: rateText(t, host.effectiveRate),
          })
        }}</span>
      </template>
      <template #actions>
        <div class="rate" data-host-rate>
          <span class="rate-label" aria-hidden="true">{{ t('resources.rate.label') }}</span>
          <NInputNumber
            :value="rateSeconds"
            :min="MIN_RATE / 1000"
            :max="MAX_RATE / 1000"
            :step="0.1"
            :precision="1"
            :update-value-on-input="false"
            size="small"
            class="rate-pick"
            :input-props="{ 'aria-label': t('resources.rate.aria'), inputmode: 'decimal' }"
            :title="t('resources.rate.range')"
            data-host-rate-input
            @update:value="setRateSeconds"
          >
            <template #suffix>{{ t('resources.rate.unit') }}</template>
          </NInputNumber>
          <span v-if="bandwidthHint" class="rate-hint" data-host-bandwidth>{{ bandwidthHint }}</span>
        </div>
        <div class="range" role="group" :aria-label="t('resources.rangeLabel')" data-host-range>
          <button
            v-for="x in HOST_RANGES"
            :key="x"
            type="button"
            class="seg"
            :class="{ on: range === x }"
            :aria-pressed="range === x"
            :data-range="x"
            @click="host.setRange(x)"
          >
            {{ rangeText(x) }}
          </button>
        </div>
      </template>
    </PageHead>

    <StateView
      :loading="!host.loaded && host.loading"
      :error="!host.loaded ? host.error : null"
      @retry="host.loadSnapshot()"
    >
      <Card v-if="snap && !snap.supported" tone="warn" data-host-unsupported>
        <div class="whole">
          <b>{{ t('resources.unsupported') }}</b>
          <span>{{ t('resources.unsupportedHint') }}</span>
        </div>
      </Card>

      <div v-else-if="snap" class="stack">
        <nav ref="tocEl" class="toc" :aria-label="t('resources.toc')" data-toc-bar>
          <a
            v-for="x in toc"
            :key="x.id"
            :href="`#${x.id}`"
            class="toc-item"
            :class="{ on: current === x.id }"
            :aria-current="current === x.id ? 'location' : undefined"
            :data-toc="x.id"
            @click.prevent="go(x.id)"
            ><span v-if="!x.same" class="toc-code">{{ x.code }}</span
            >{{ x.name }}</a
          >
        </nav>
        <Notice v-if="sampler && sampler.errors.length" tone="warn" data-sampler-errors>
          {{
            t('resources.samplerErrors', {
              list: sampler.errors.map((e) => `${e.source}: ${e.message}`).join('；'),
            })
          }}
        </Notice>

        <!-- CPU -->
        <Card id="cpu" aria-labelledby="cpu-title" data-section="cpu">
          <CardHead code="CPU" :title="t('resources.section.cpu')" title-id="cpu-title" />
          <p class="nowrow">
            <template v-if="core === null">
              <b class="mono" data-cpu-now>{{ nowPct(snap.cpu?.total_percent) }}</b>
              <span class="muted">{{ t('resources.cpu.cores', { n: snap.cpu?.cores ?? 0 }) }}</span>
            </template>
            <template v-else>
              <b class="mono" data-cpu-now>{{ nowPct(snap.cpu?.per_core_percent?.[Number(core)]) }}</b>
              <span class="muted" data-core-focus>{{ t('resources.cpu.core', { n: core }) }}</span>
            </template>
          </p>
          <div class="split">
            <HostChart
              class="main"
              :times="times"
              :lines="cpuChart.lines"
              unit="percent"
              :stacked="cpuChart.stacked"
              :range="range"
              :empty-text="emptyText"
              :label="aria(t('resources.section.cpu'))"
            />
            <div v-if="snap.cpu?.load" class="side" data-load>
              <span class="side-title">{{ t('resources.cpu.load') }}</span>
              <div class="kv">
                <span>{{ t('resources.cpu.load1') }}</span><b class="mono">{{
                  formatValue(snap.cpu.load.one, 'load')
                }}</b>
              </div>
              <div class="kv">
                <span>{{ t('resources.cpu.load5') }}</span><b class="mono">{{
                  formatValue(snap.cpu.load.five, 'load')
                }}</b>
              </div>
              <div class="kv">
                <span>{{ t('resources.cpu.load15') }}</span><b class="mono">{{
                  formatValue(snap.cpu.load.fifteen, 'load')
                }}</b>
              </div>
              <div v-if="snap.cpu.steal_percent" class="kv">
                <span>{{ t('resources.cpu.steal') }}</span><b class="mono">{{
                  formatValue(snap.cpu.steal_percent, 'percent')
                }}</b>
              </div>
            </div>
          </div>
          <ul v-if="cores.length" class="cores" data-cores>
            <li v-for="c in cores" :key="c.id">
              <button
                type="button"
                class="core"
                :aria-pressed="core === c.id"
                :data-core="c.id"
                @click="toggleCore(c.id)"
              >
                <span class="core-name">{{ t('resources.cpu.core', { n: c.id }) }}</span>
                <Sparkline :values="c.values" :width="120" :height="28" />
                <span class="mono core-now">{{ nowPct(c.now) }}</span>
              </button>
            </li>
          </ul>
        </Card>

        <!-- memory -->
        <Card id="memory" aria-labelledby="mem-title" data-section="memory">
          <CardHead code="MEM" :title="t('resources.section.memory')" title-id="mem-title" />
          <p v-if="snap.memory" class="nowrow">
            <b class="mono" data-mem-now
              >{{ formatBytes(snap.memory.used_bytes) }} / {{ formatBytes(snap.memory.total_bytes) }}</b
            >
            <span class="muted">{{
              t('resources.memory.availableNow', { v: formatBytes(snap.memory.available_bytes) })
            }}</span>
          </p>
          <div class="split">
            <HostChart
              class="main"
              :times="times"
              :lines="memLines"
              unit="bytes"
              stacked
              :range="range"
              :empty-text="t('chart.noData')"
              :label="aria(t('resources.section.memory'))"
            />
            <div v-if="snap.memory" class="side">
              <RingChart
                v-if="memRing"
                class="mem-ring"
                :segments="memRing"
                :label="t('resources.section.memory')"
                :center="formatBytes(snap.memory.used_bytes)"
                :sub="t('resources.memory.used')"
                data-mem-ring
              />
              <div v-if="snap.capabilities.memory_pressure" class="kv" data-pressure>
                <span :title="t('resources.memory.pressureHint')">{{
                  t('resources.memory.pressure')
                }}</span><b class="mono">{{
                  formatValue(snap.memory.pressure_some_avg60 ?? 0, 'percent')
                }}</b>
              </div>
              <div class="kv" data-swap>
                <span>{{ t('resources.memory.swap') }}</span><b class="mono">{{
                  snap.capabilities.swap
                    ? `${formatBytes(snap.memory.swap_used_bytes)} / ${formatBytes(snap.memory.swap_total_bytes)}`
                    : t('resources.memory.noSwap')
                }}</b>
              </div>
              <div
                v-if="snap.capabilities.swap"
                class="bar"
                role="meter"
                :aria-valuenow="Math.round(swapPct)"
                aria-valuemin="0"
                aria-valuemax="100"
                :aria-label="t('resources.memory.swap')"
                data-swap-bar
                :data-tone="swapPct >= 90 ? 'warn' : 'ok'"
              >
                <span class="fill" :class="{ 't-warn': swapPct >= 90 }" :style="{ width: `${swapPct}%` }" />
              </div>
            </div>
          </div>
        </Card>

        <!-- GPU -->
        <Card id="gpu" aria-labelledby="gpu-title" data-section="gpu">
          <CardHead code="GPU" :title="t('resources.section.gpu')" title-id="gpu-title" />
          <p v-if="!snap.gpu_detected" class="line" data-no-gpu>{{ t('resources.gpu.none') }}</p>
          <GpuCard
            v-for="g in snap.gpus"
            v-else
            :key="g.id"
            :gpu="g"
            :series="r"
            :range="range"
            :empty-text="emptyText"
          />
        </Card>

        <!-- disks -->
        <Card id="disk" aria-labelledby="disk-title" data-section="disk">
          <CardHead code="DISK" :title="t('resources.section.disk')" title-id="disk-title" />
          <DiskColumns :disks="snap.disks" :warning="disk.warning" :critical="disk.critical" />
          <div v-if="ioDisks.length" class="grid">
            <section v-for="dev in ioDisks" :key="dev" class="cell" :data-diskio="dev">
              <h3 class="cell-title mono">{{ dev }}</h3>
              <HostChart
                :times="times"
                :lines="[
                  {
                    key: 'read',
                    label: t('resources.disk.read'),
                    values: valuesOf(r, `diskio.read{${dev}}`),
                    color: 1,
                  },
                  {
                    key: 'write',
                    label: t('resources.disk.write'),
                    values: valuesOf(r, `diskio.write{${dev}}`),
                    color: 2,
                  },
                ]"
                unit="bytes_per_second"
                :range="range"
                size="sm"
                :empty-text="emptyText"
                :label="aria(t('resources.disk.ioAria', { dev }))"
              />
            </section>
          </div>
        </Card>

        <!-- network -->
        <Card id="network" aria-labelledby="net-title" data-section="network">
          <CardHead code="NET" :title="t('resources.section.network')" title-id="net-title" />
          <p v-if="!ifaces.length" class="line">
            {{ collecting ? t('resources.collecting') : t('resources.net.none') }}
          </p>
          <div v-else class="grid">
            <section v-for="i in ifaces" :key="i" class="cell" :data-iface="i">
              <h3 class="cell-title">
                <span class="mono">{{ i }}</span>
                <span v-if="netNow(i)?.rx_bytes_per_second !== undefined" class="mono cell-now" data-net-now
                  >{{ t('resources.net.rx') }}
                  {{ formatValue(netNow(i)!.rx_bytes_per_second!, 'bytes_per_second') }} ·
                  {{ t('resources.net.tx') }}
                  {{ formatValue(netNow(i)!.tx_bytes_per_second ?? 0, 'bytes_per_second') }}</span
                >
              </h3>
              <HostChart
                :times="times"
                :lines="[
                  { key: 'rx', label: t('resources.net.rx'), values: valuesOf(r, `net.rx{${i}}`), color: 1 },
                  { key: 'tx', label: t('resources.net.tx'), values: valuesOf(r, `net.tx{${i}}`), color: 2 },
                ]"
                unit="bytes_per_second"
                :range="range"
                size="sm"
                :empty-text="emptyText"
                :label="aria(t('resources.net.aria', { iface: i }))"
              />
            </section>
          </div>
        </Card>

        <!-- temperatures and power -->
        <Card id="power" aria-labelledby="power-title" data-section="power">
          <CardHead code="TEMP" :title="t('resources.section.power')" title-id="power-title" />
          <TempGauges v-if="gauges.length" :gauges="gauges" />
          <p v-else class="line">{{ t('resources.power.noSensors') }}</p>
          <div class="power-row" data-power>
            <span
              v-if="!snap.power.batteries.length && snap.power.ac_online === undefined"
              class="note"
              data-no-battery
            >
              {{ t('resources.power.noBattery') }}
            </span>
            <template v-else>
              <span v-if="snap.power.ac_online !== undefined" class="pk" data-ac>
                {{ t('resources.power.ac')
                }}<b :class="snap.power.ac_online ? 'ok' : 'warn'">{{
                  snap.power.ac_online ? t('resources.power.acOn') : t('resources.power.acOff')
                }}</b>
              </span>
              <span v-for="b in snap.power.batteries" :key="b.name" class="pk" :data-battery="b.name">
                {{ t('resources.power.battery', { name: b.name })
                }}<b class="mono"
                  >{{ b.capacity_percent ?? '—' }}% · {{ batteryStatus(b.status)
                  }}<template v-if="b.seconds_remaining !== undefined">
                    ·
                    {{
                      t('resources.power.remaining', { span: formatSpan(b.seconds_remaining, t) })
                    }}</template
                  ></b
                >
              </span>
              <span v-if="snap.power.batteries.length" class="pk" data-outage>
                {{
                  outage === null
                    ? t('resources.power.noOutage')
                    : t('resources.power.lastOutage', {
                        time: formatPoint(new Date(outage * 1000).toISOString(), t),
                      })
                }}
              </span>
            </template>
          </div>
        </Card>

        <!-- top -->
        <Card id="top" aria-labelledby="top-title" data-section="top">
          <CardHead code="TOP" :title="t('resources.section.top')" title-id="top-title" />
          <div class="tops">
            <section v-for="c in tops" :key="c.by" class="top" :data-top="c.by">
              <h3 class="cell-title top-title">
                {{ t(`resources.top.${c.by}`) }}
                <small v-if="c.share !== null" class="mono share" data-top-share>{{
                  t('resources.top.managed', { v: c.share })
                }}</small>
              </h3>
              <p v-if="!c.top || (!c.top.items.length && c.top.total === undefined)" class="note">
                {{ t('resources.top.empty') }}
              </p>
              <ol v-if="c.top && (c.top.items.length || c.top.total !== undefined)">
                <li v-for="it in c.top.items" :key="it.unit">
                  <RouterLink :to="unitRoute(it.unit)" class="name" :title="it.title">{{
                    it.title
                  }}</RouterLink>
                  <span class="mono val">{{ topValue(c.by, it.value) }}</span>
                  <span class="rank-bar" aria-hidden="true"
                    ><span
                      class="rank-fill"
                      data-rank-fill
                      :style="{ width: `${c.max > 0 ? (it.value / c.max) * 100 : 0}%` }"
                  /></span>
                </li>
                <li v-if="c.top.total !== undefined" class="other" data-top-other>
                  <span class="name">{{ t('resources.top.other') }}</span>
                  <span class="mono val">{{ topValue(c.by, c.top.other) }}</span>
                </li>
              </ol>
            </section>
          </div>
        </Card>
      </div>
    </StateView>
  </div>
</template>

<style scoped>
.resources {
  display: flex;
  flex-direction: column;
  gap: var(--gap, 1rem);
}
.stack {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}
/* Room for the top bar and the sticky section bar above a card it jumps to. */
.stack > :deep(section),
.stack > section {
  scroll-margin-top: calc(var(--topbar-h, 3.5rem) + 4.5rem);
}
.toc {
  position: sticky;
  top: var(--topbar-h, 3.5rem);
  z-index: 15;
  display: flex;
  gap: 0.25rem;
  overflow-x: auto;
  scrollbar-width: none;
  padding: 0.375rem;
  border: 1px solid var(--line);
  border-radius: var(--r-lg);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
}
.toc::-webkit-scrollbar {
  display: none;
}
@supports not (backdrop-filter: blur(1px)) {
  .toc {
    background: var(--card);
  }
}
.toc-item {
  flex: none;
  display: flex;
  align-items: center;
  gap: 0.5rem;
  height: 2rem;
  padding: 0 0.875rem;
  border-radius: var(--r-sm);
  color: var(--text-2);
  font-size: var(--fs-sm);
  text-decoration: none;
  white-space: nowrap;
  transition:
    background var(--ease),
    color var(--ease);
}
.toc-item:hover {
  background: var(--hover);
  text-decoration: none;
}
.toc-item.on {
  background: var(--accent-soft);
  color: var(--text);
}
.toc-code {
  font-family: var(--font-mono);
  font-size: var(--fs-eyebrow);
  letter-spacing: 0.14em;
  color: var(--text-3);
}
.toc-item.on .toc-code {
  color: var(--accent);
}
.rate {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.5rem;
}
.rate-label {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.rate-pick {
  width: 8.25rem;
}
.rate-hint {
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
}
.range {
  display: flex;
  gap: 2px;
  padding: 0.1875rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
}
.seg {
  height: 1.75rem;
  padding: 0 0.75rem;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-xs);
  cursor: pointer;
  white-space: nowrap;
}
.seg:hover {
  background: var(--hover);
}
.seg.on {
  background: var(--accent-soft);
  color: var(--text);
}
.whole {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 1.75rem 1.25rem;
  text-align: center;
  color: var(--text-2);
}
.nowrow {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  margin: 0;
  padding: 0.875rem 1.125rem 0;
}
.nowrow b {
  font-size: var(--fs-lg);
}
.head-now {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
}
.head-now b {
  font-size: var(--fs-lg);
}
.muted {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.split {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(9.375rem, 12.5rem);
  gap: 0.75rem 1.25rem;
  padding: 0.875rem 1.125rem;
}
.side {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  margin: 0;
}
.side-title {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.kv {
  display: flex;
  justify-content: space-between;
  gap: 0.75rem;
  font-size: var(--fs-sm);
}
.kv span {
  color: var(--text-2);
}
.ok {
  color: var(--ok);
}
.warn {
  color: var(--warn);
}
.cores {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(12.5rem, 1fr));
  gap: 0.375rem 1.125rem;
  margin: 0;
  padding: 0 1.125rem 0.875rem;
  list-style: none;
}
.core {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  margin: 0 -0.375rem;
  padding: 0.125rem 0.375rem;
  box-sizing: content-box;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: var(--fs-xs);
  text-align: left;
  cursor: pointer;
}
.core:hover {
  background: var(--hover);
}
.core[aria-pressed='true'] {
  background: var(--accent-soft);
}
.core[aria-pressed='true'] .core-name {
  color: var(--text);
}
.core-name {
  width: 3rem;
  color: var(--text-3);
}
.core-now {
  margin-left: auto;
}
.note {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.line {
  margin: 0;
  padding: 1rem 1.125rem;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.bar {
  height: 0.5rem;
  border-radius: 0.25rem;
  background: var(--line);
  overflow: hidden;
}
/* A capacity fill fades in from a light tint to its full tone at the used end. */
/* A new value slides there (SPEC-0021); the tone switches at once. */
.fill {
  transition: width 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
  --tone: var(--accent);
  display: block;
  height: 100%;
  border-radius: 0.25rem;
  background: var(--tone);
  background: linear-gradient(90deg, color-mix(in oklab, var(--tone) 35%, transparent), var(--tone));
}
.fill.t-warn {
  --tone: var(--warn);
}
.fill.t-danger {
  --tone: var(--danger);
}
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(26.25rem, 100%), 1fr));
  border-top: 1px solid var(--line);
}
.cell {
  min-width: 0;
  padding: 0.875rem 1.125rem;
}
.cell-title {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 0.625rem;
  margin: 0 0 0.5rem;
  font-size: var(--fs-sm);
  font-weight: 600;
}
.cell-now {
  font-size: var(--fs-xs);
  font-weight: 400;
  color: var(--text-2);
}
.two {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(20rem, 100%), 1fr));
  gap: 1rem 1.5rem;
  padding: 0.875rem 1.125rem;
}
.col {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
}
.power-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem 2.25rem;
  padding: 0.75rem 1.125rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
  border-top: 1px solid var(--line);
}
.pk b {
  margin-left: 0.625rem;
  font-weight: 600;
  color: var(--text);
}
.pk b.ok {
  color: var(--ok);
}
.pk b.warn {
  color: var(--warn);
}
.kvt {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--fs-sm);
}
.kvt th,
.kvt td {
  padding: 0.25rem 0;
  text-align: left;
  border-bottom: 1px solid var(--line);
}
.kvt th {
  font-size: var(--fs-xs);
  font-weight: 500;
  color: var(--text-3);
}
.tops {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(15rem, 100%), 1fr));
  gap: 0.75rem 1.5rem;
  padding: 0.875rem 1.125rem;
}
.top ol {
  margin: 0;
  padding: 0;
  list-style: none;
}
.top li {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 0 0.75rem;
  padding: 0.3125rem 0;
  border-bottom: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.mem-ring {
  margin: 0.25rem auto 0.75rem;
}
.top-title {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
}
.share {
  font-size: var(--fs-xs);
  font-weight: 400;
  color: var(--text-3);
}
.rank-bar {
  flex-basis: 100%;
  height: 0.25rem;
  margin: 0.3125rem 0 0.0625rem;
  border-radius: 2px;
  background: var(--line);
}
.rank-fill {
  display: block;
  height: 100%;
  border-radius: 2px;
  background: var(--accent);
  transition: width 0.6s cubic-bezier(0.2, 0.7, 0.2, 1);
}
.top .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.top .val {
  flex: none;
  white-space: nowrap;
}
.top .other {
  color: var(--text-3);
}
@media (prefers-reduced-motion: reduce) {
  .rank-fill,
  .fill {
    transition: none;
  }
}
@media (max-width: 47.9375em) {
  .split {
    grid-template-columns: minmax(0, 1fr);
    padding: 0.75rem 1rem;
  }
  .cores,
  .two,
  .tops {
    padding-inline: 1rem;
  }
  .cell {
    padding: 0.75rem 1rem;
  }
  .rate {
    flex: 1 1 100%;
  }
  .rate-pick {
    width: 8.75rem;
  }
  .range {
    flex: 1;
    min-width: 0;
    width: 100%;
  }
  .seg {
    /* Six equal segments that always fit a 375 px phone: no content-based
       width, so "24 小时" cannot push "7 天" off the screen. */
    flex: 1 1 0;
    min-width: 0;
    height: 2.25rem;
    padding: 0 2px;
    white-space: nowrap;
  }
}
</style>
