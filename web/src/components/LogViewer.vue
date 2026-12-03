<script setup lang="ts">
// Live log view: virtual scrolling on the terminal background (the same dark
// panel in both themes), a time column, filtering and ANSI colours. The
// pause control and the follow indicator are in the logs card's head; the
// buffer lives in the logs store.
import { NInput, NSwitch, NTag, NVirtualList } from 'naive-ui'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useLogsStore } from '@/stores/logs'
import type { LogLine } from '@/api/types'
import { ansiClasses, parseAnsi, stripAnsi, type AnsiSegment } from '@/utils/ansi'
import { remPx } from '@/utils/rem'

const props = defineProps<{ unitId: string }>()
const store = useLogsStore()
const { t, te } = useI18n()
const filter = ref('')
const follow = ref(true)
const list = ref<InstanceType<typeof NVirtualList> | null>(null)

store.state(props.unitId)
const st = computed(() => store.byUnit[props.unitId] ?? store.state(props.unitId))

const pad = (n: number) => String(n).padStart(2, '0')
function clock(iso: string | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) || d.getFullYear() < 2000
    ? ''
    : `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

// Parse each line once; lines are immutable once received.
const parsed = new WeakMap<LogLine, { plain: string; segments: AnsiSegment[]; time: string }>()
function view(l: LogLine) {
  let v = parsed.get(l)
  if (!v) {
    v = { plain: stripAnsi(l.text).toLowerCase(), segments: parseAnsi(l.text), time: clock(l.time) }
    parsed.set(l, v)
  }
  return v
}

const unavailableText = computed(() => {
  const u = st.value.unavailable
  if (st.value.status !== 'unavailable' || !u) return ''
  return te(`logs.unavailable.${u.cause}`) ? t(`logs.unavailable.${u.cause}`) : t('logs.unavailable.other')
})

const rows = computed(() => {
  const f = filter.value.trim().toLowerCase()
  const out: { key: number; segments: AnsiSegment[]; time: string; gap?: boolean; error?: boolean }[] = []
  st.value.lines.forEach((l, i) => {
    if (l.gap) {
      out.push({ key: i, segments: [], time: '', gap: true }) // always shown, even when filtering
      return
    }
    const v = view(l)
    if (!f || v.plain.includes(f))
      out.push({ key: i, segments: v.segments, time: v.time, error: l.error === true })
  })
  return out
})

function scrollToEnd(): void {
  if (!follow.value || st.value.paused) return
  void nextTick(() => list.value?.scrollTo({ position: 'bottom' }))
}

watch(() => rows.value.length, scrollToEnd)
// The follow switch is the one place that says whether the view sticks to the end.
defineExpose({ follow })
onMounted(() => store.follow(props.unitId))
onBeforeUnmount(() => store.stop(props.unitId))
</script>

<template>
  <div class="logs" data-log-viewer>
    <div class="toolbar">
      <NInput v-model:value="filter" size="small" clearable :placeholder="t('logs.search')" class="filter" />
      <span v-if="filter" class="count">{{ t('logs.matches', { count: rows.length }) }}</span>
      <NTag v-if="st.paused && st.held.length" size="small" type="warning">
        {{ t('logs.held', { count: st.held.length }) }}
      </NTag>
      <NTag v-if="st.status === 'error'" size="small" type="error">{{ t('logs.disconnected') }}</NTag>
      <span class="follow">
        <NSwitch v-model:value="follow" size="small" />
        {{ t('logs.follow') }}
      </span>
    </div>
    <div class="terminal">
      <div v-if="unavailableText" class="empty unavailable" data-logs-unavailable>
        <span>{{ unavailableText }}</span>
        <span v-if="st.unavailable?.detail" class="detail mono">{{ st.unavailable.detail }}</span>
      </div>
      <div v-else-if="rows.length === 0" class="empty">{{ t('logs.empty') }}</div>
      <NVirtualList
        v-else
        ref="list"
        class="viewport mono"
        :items="rows"
        :item-size="remPx(1.375)"
        key-field="key"
      >
        <template #default="{ item }">
          <div v-if="item.gap" class="line gap" data-log-gap>{{ t('logs.gap') }}</div>
          <div v-else class="line" :class="{ err: item.error }" :data-log-error="item.error ? '' : undefined">
            <span class="time">{{ item.time }}</span>
            <span class="text"
              ><span v-for="(seg, i) in item.segments" :key="i" :class="ansiClasses(seg.style)">{{
                seg.text
              }}</span></span
            >
          </div>
        </template>
      </NVirtualList>
    </div>
  </div>
</template>

<style scoped>
.logs {
  display: flex;
  flex-direction: column;
}
.toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.5rem 0.75rem;
  border-bottom: 1px solid var(--line);
}
.filter {
  width: 12.5rem;
}
.count {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.follow {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  margin-left: auto;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.terminal {
  background: var(--terminal-bg);
  color: var(--terminal-text);
}
.viewport {
  height: 20rem;
  font-size: 0.78125rem;
  background: transparent;
}
.viewport :deep(.n-scrollbar-rail) {
  --n-scrollbar-color: var(--terminal-dim);
}
.line {
  display: flex;
  gap: 0.875rem;
  height: 1.375rem;
  padding: 0 1rem;
  line-height: 1.375rem;
  white-space: pre;
  overflow: hidden;
  text-overflow: ellipsis;
}
.text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.time {
  flex: none;
  color: var(--terminal-dim);
}
.err .text {
  color: var(--ansi-1);
}
.unavailable {
  flex-direction: column;
  gap: 0.375rem;
  padding: 0 1.5rem;
  text-align: center;
}
.unavailable .detail {
  max-width: 100%;
  font-size: var(--fs-xs);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.gap {
  font-style: italic;
  color: var(--warn);
}
.empty {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 20rem;
  color: var(--terminal-dim);
  font-size: var(--fs-sm);
}
@media (max-width: 47.9375em) {
  .filter {
    width: 100%;
  }
  .follow {
    margin-left: 0;
  }
}
</style>
