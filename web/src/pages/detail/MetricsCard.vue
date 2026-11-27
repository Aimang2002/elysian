<script setup lang="ts">
// The resource card (design guide 6.4): CPU and memory as two charts side by
// side (stacked when narrow), the range control, and a table of the same
// points for assistive technology and copying. The range is remembered in
// this browser; the series refresh while the page is visible.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { useMetricRange, useMetrics } from '@/composables/useMetrics'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import { CHART_RANGES, RANGE_TICKS, clock, fmt, type ChartRange } from '@/ui/chart'
import MetricChart from '@/ui/MetricChart.vue'
import { formatPoint } from '@/utils/format'

const props = defineProps<{ unit: UnitView }>()
const { t } = useI18n()

const range = useMetricRange()
const supported = computed(() => props.unit.capabilities.includes('stats'))
const { cpu, memory, cpuNow, memoryNow } = useMetrics(
  () => props.unit.id,
  range,
  () => supported.value,
)
const showTable = ref(false)
const name = computed(() => props.unit.unit.metadata.title || props.unit.unit.metadata.name)

const rangeText = (r: ChartRange) => t(`metrics.range.${r}`)
const panels = computed(() => [
  {
    key: 'cpu',
    title: t('metrics.cpu'),
    unit: '%' as const,
    series: cpu.value,
    now: cpuNow.value === null ? '—' : `${fmt(cpuNow.value)}%`,
    aria: t('metrics.aria', { name: name.value, what: t('metrics.cpu'), range: rangeText(range.value) }),
  },
  {
    key: 'memory',
    title: t('metrics.memory'),
    unit: 'MB' as const,
    series: memory.value,
    now: memoryNow.value === null ? '—' : `${fmt(memoryNow.value)} MB`,
    aria: t('metrics.aria', { name: name.value, what: t('metrics.memory'), range: rangeText(range.value) }),
  },
])

// The table lists the points of the range, newest first.
const rows = computed(() => {
  const out: Array<{ time: string; cpu: string; memory: string }> = []
  const wide = range.value === '6h' || range.value === '24h'
  for (let i = cpu.value.times.length - 1; i >= 0; i--) {
    const c = cpu.value.values[i]
    const m = memory.value.values[i]
    if (c === null || c === undefined) continue
    out.push({
      time: clock(cpu.value.times[i]!, !wide),
      cpu: fmt(c),
      memory: m === null || m === undefined ? '—' : fmt(m),
    })
  }
  return out
})
const hasRows = computed(() => rows.value.length > 0)

// When the history covers less than 80% of the range, say where it begins, so
// a chart that looks empty is not read as "the service did nothing".
const historyNote = computed(() => {
  const { times, values } = cpu.value
  const at = values.findIndex((v) => v !== null)
  if (at < 0) return ''
  const first = times[at]!
  const nowSec = Date.now() / 1000
  if (nowSec - first >= RANGE_TICKS[range.value].window * 0.8) return ''
  const d = new Date(first * 1000)
  const sameDay = d.toDateString() === new Date().toDateString()
  return t('metrics.since', { time: sameDay ? clock(first, false) : formatPoint(d.toISOString(), t) })
})
</script>

<template>
  <Card aria-labelledby="metrics-title" data-metrics-card>
    <CardHead code="METRICS" :title="t('metrics.title')" title-id="metrics-title" stack>
      <div class="range" role="group" :aria-label="t('metrics.rangeLabel')">
        <button
          v-for="r in CHART_RANGES"
          :key="r"
          type="button"
          class="seg"
          :class="{ on: range === r }"
          :aria-pressed="range === r"
          :data-range="r"
          @click="range = r"
        >
          {{ rangeText(r) }}
        </button>
      </div>
      <button
        v-if="supported"
        type="button"
        class="seg table-toggle"
        :class="{ on: showTable }"
        :aria-pressed="showTable"
        data-table-toggle
        @click="showTable = !showTable"
      >
        {{ t('metrics.table') }}
      </button>
    </CardHead>

    <p v-if="!supported" class="note" data-metrics-unsupported>{{ t('chart.unsupported') }}</p>
    <template v-else>
      <p v-if="historyNote" class="history" data-history-note>{{ historyNote }}</p>
      <div class="charts">
        <section v-for="p in panels" :key="p.key" class="panel" :data-chart="p.key">
          <div class="panel-head">
            <h3 class="panel-title">{{ p.title }}</h3>
            <span class="now"
              ><span class="now-value" data-now>{{ p.now }}</span
              ><span class="now-label">{{ t('metrics.now') }}</span></span
            >
          </div>
          <MetricChart :series="p.series" :unit="p.unit" :label="p.aria" :range="range" />
        </section>
      </div>
      <div v-if="showTable" class="table-wrap" data-metrics-table>
        <p v-if="!hasRows" class="note">{{ t('chart.noData') }}</p>
        <table v-else>
          <caption class="sr-only">
            {{
              t('metrics.table')
            }}
          </caption>
          <thead>
            <tr>
              <th scope="col">{{ t('metrics.time') }}</th>
              <th scope="col">{{ t('metrics.cpuUnit') }}</th>
              <th scope="col">{{ t('metrics.memoryUnit') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(r, i) in rows" :key="i">
              <td>{{ r.time }}</td>
              <td>{{ r.cpu }}</td>
              <td>{{ r.memory }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </Card>
</template>

<style scoped>
.range {
  display: flex;
  gap: 2px;
  padding: 3px;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
}
.seg {
  height: 28px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-xs);
  cursor: pointer;
  white-space: nowrap;
  transition: background var(--ease);
}
.seg:hover {
  background: var(--hover);
}
.seg.on {
  background: var(--accent-soft);
  color: var(--text);
}
.table-toggle {
  border: 1px solid var(--line-2);
  height: 34px;
  flex: none;
}
/* Narrow phones: the ranges scroll inside their own track, so 数据表 stays
   whole and the page never scrolls sideways. */
@media (max-width: 399px) {
  .range {
    flex: 1 1 auto;
    min-width: 0;
    overflow-x: auto;
    scrollbar-width: none;
  }
  .range::-webkit-scrollbar {
    display: none;
  }
  .range .seg {
    flex: none;
  }
}
.history {
  margin: 0;
  padding: 8px 20px 0;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.charts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(400px, 100%), 1fr));
}
.panel {
  min-width: 0;
  padding: 16px 18px 12px;
}
.panel + .panel {
  border-left: 1px solid var(--line);
}
.panel-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
}
.panel-title {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 600;
}
.now {
  display: flex;
  align-items: baseline;
  gap: 6px;
}
.now-value {
  font-family: var(--font-mono);
  font-size: 20px;
  font-weight: 600;
}
.now-label {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.note {
  margin: 0;
  padding: 28px 20px;
  text-align: center;
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.table-wrap {
  max-height: 260px;
  overflow: auto;
  border-top: 1px solid var(--line);
}
table {
  width: 100%;
  border-collapse: collapse;
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
}
th,
td {
  padding: 6px 20px;
  text-align: left;
  border-bottom: 1px solid var(--line);
}
th {
  position: sticky;
  top: 0;
  background: var(--pop);
  color: var(--text-3);
  font-weight: 500;
}
@media (max-width: 767px) {
  .panel {
    padding: 14px 16px 10px;
  }
  .panel + .panel {
    border-left: 0;
    border-top: 1px solid var(--line);
  }
  .range {
    flex: 1;
  }
  .seg {
    flex: 1;
    height: 36px;
    min-width: 44px;
  }
  .table-toggle {
    flex: none;
  }
}
</style>
