<script setup lang="ts">
// Live log view: virtual scrolling, pause/resume, filtering and ANSI
// colours. The buffer lives in the logs store.
import { NButton, NInput, NSpace, NSwitch, NTag, NVirtualList } from 'naive-ui'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { useLogsStore } from '@/stores/logs'
import type { LogLine } from '@/api/types'
import { ansiClasses, parseAnsi, stripAnsi, type AnsiSegment } from '@/utils/ansi'

const props = defineProps<{ unitId: string }>()
const store = useLogsStore()
const { t } = useI18n()
const filter = ref('')
const follow = ref(true)
const list = ref<InstanceType<typeof NVirtualList> | null>(null)

store.state(props.unitId)
const st = computed(() => store.byUnit[props.unitId] ?? store.state(props.unitId))

// Parse each line once; lines are immutable once received.
const parsed = new WeakMap<LogLine, { plain: string; segments: AnsiSegment[] }>()
function view(l: LogLine) {
  let v = parsed.get(l)
  if (!v) {
    v = { plain: stripAnsi(l.text).toLowerCase(), segments: parseAnsi(l.text) }
    parsed.set(l, v)
  }
  return v
}

const rows = computed(() => {
  const f = filter.value.trim().toLowerCase()
  const out: { key: number; segments: AnsiSegment[]; gap?: boolean }[] = []
  st.value.lines.forEach((l, i) => {
    if (l.gap) {
      out.push({ key: i, segments: [], gap: true }) // always shown, even when filtering
      return
    }
    const v = view(l)
    if (!f || v.plain.includes(f)) out.push({ key: i, segments: v.segments })
  })
  return out
})

function scrollToEnd(): void {
  if (!follow.value || st.value.paused) return
  void nextTick(() => list.value?.scrollTo({ position: 'bottom' }))
}

watch(() => rows.value.length, scrollToEnd)
onMounted(() => store.follow(props.unitId))
onBeforeUnmount(() => store.stop(props.unitId))
</script>

<template>
  <div class="logs">
    <NSpace class="toolbar" align="center" :size="8">
      <NButton size="small" @click="store.setPaused(unitId, !st.paused)">
        {{ st.paused ? t('logs.resume') : t('logs.pause') }}
      </NButton>
      <NTag v-if="st.paused && st.held.length" size="small" type="warning">
        {{ t('logs.held', { count: st.held.length }) }}
      </NTag>
      <NInput
        v-model:value="filter"
        size="small"
        clearable
        :placeholder="t('logs.search')"
        style="width: 200px"
      />
      <span v-if="filter" class="tone-muted">{{ t('logs.matches', { count: rows.length }) }}</span>
      <span class="follow">
        <NSwitch v-model:value="follow" size="small" />
        {{ t('logs.follow') }}
      </span>
      <NTag v-if="st.status === 'error'" size="small" type="error">{{ t('logs.disconnected') }}</NTag>
    </NSpace>
    <div v-if="rows.length === 0" class="empty tone-muted">{{ t('logs.empty') }}</div>
    <NVirtualList v-else ref="list" class="viewport mono" :items="rows" :item-size="20" key-field="key">
      <template #default="{ item }">
        <div v-if="item.gap" class="line gap tone-warn" data-log-gap>{{ t('logs.gap') }}</div>
        <div v-else class="line">
          <span v-for="(seg, i) in item.segments" :key="i" :class="ansiClasses(seg.style)">{{
            seg.text
          }}</span>
        </div>
      </template>
    </NVirtualList>
  </div>
</template>

<style scoped>
.logs {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.gap {
  font-style: italic;
}
.follow {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
}
.viewport {
  height: 60vh;
  min-height: 240px;
  border: 1px solid var(--ops-border);
  border-radius: 6px;
  background: var(--ops-surface);
  font-size: 12.5px;
}
.line {
  height: 20px;
  line-height: 20px;
  padding: 0 8px;
  white-space: pre;
  overflow: hidden;
  text-overflow: ellipsis;
}
.empty {
  padding: 32px;
  text-align: center;
}
</style>
