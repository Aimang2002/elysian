<script setup lang="ts">
// One source board (DOCKER, PROC, ...): the units of one provider, drawn
// from that provider's own `display` (code and title come from the server).
// Each row is a link: dot, title with "name · meta", the near-hour CPU
// curve and the state word. Quiet rows have no fill; rows that need
// attention have the soft fill of their colour, and their curve too.
import { EllipsisHorizontal } from '@vicons/ionicons5'
import { NDropdown, NIcon } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { BatchAction, UnitView } from '@/api/types'
import { unitRoute } from '@/router'
import { rowMeta } from '@/status/describe'
import { present } from '@/status/present'
import type { BoardDisplay } from '@/stores/meta'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import Sparkline from '@/ui/Sparkline.vue'
import StatusDot from '@/ui/StatusDot.vue'

const props = defineProps<{
  display: BoardDisplay
  units: UnitView[]
  /** Near-hour CPU curves by unit id. */
  sparks: Record<string, ReadonlyArray<number | null>>
  now: number
}>()
const emit = defineEmits<{ batch: [action: BatchAction, ids: string[]] }>()
const { t, te } = useI18n()

const rows = computed(() =>
  props.units.map((u) => {
    const pr = present(u)
    return {
      u,
      pr,
      title: u.unit.metadata.title || u.unit.metadata.name,
      meta: rowMeta(u, props.now, t, te),
      // Rows that are fine draw the curve in the accent colour; rows in
      // another state draw it in that state's colour. Paused rows and rows
      // without data fall back to the quiet line (the Sparkline decides).
      tone: pr.group === 'ok' ? ('accent' as const) : pr.tone,
    }
  }),
)

const summary = computed(() => {
  const counts = { attention: 0, unknown: 0, busy: 0 }
  for (const r of rows.value) {
    if (r.pr.group === 'attention') counts.attention++
    else if (r.pr.group === 'unknown') counts.unknown++
    else if (r.pr.group === 'busy') counts.busy++
  }
  const what = counts.attention
    ? t('overview.board.attention', { count: counts.attention })
    : counts.unknown
      ? t('overview.board.unknown', { count: counts.unknown })
      : counts.busy
        ? t('overview.board.busy', { count: counts.busy })
        : t('overview.board.allOk')
  return `${t('overview.board.count', { count: rows.value.length })} · ${what}`
})

const options = computed(() =>
  (['start', 'stop', 'restart'] as const).map((a) => ({ key: a, label: t(`overview.board.${a}`) })),
)
function onSelect(key: BatchAction): void {
  emit(
    'batch',
    key,
    props.units.map((u) => u.id),
  )
}
</script>

<template>
  <Card :aria-labelledby="`board-${display.kind}`" class="board" :data-board="display.kind">
    <CardHead :code="display.code" :title="display.title" :title-id="`board-${display.kind}`">
      <span data-board-summary>{{ summary }}</span>
      <NDropdown :options="options" trigger="click" placement="bottom-end" @select="onSelect">
        <button
          type="button"
          class="menu"
          :aria-label="t('overview.boardActions')"
          :title="t('overview.boardActions')"
          :data-board-menu="display.kind"
        >
          <NIcon :component="EllipsisHorizontal" :size="18" />
        </button>
      </NDropdown>
    </CardHead>
    <RouterLink
      v-for="r in rows"
      :key="r.u.id"
      :to="unitRoute(r.u.id)"
      class="row"
      :class="{
        'fill-warn': r.pr.group === 'attention' && r.pr.tone === 'warn',
        'fill-danger': r.pr.group === 'attention' && r.pr.tone === 'danger',
      }"
      :data-unit-row="r.u.id"
      :data-state="r.pr.key"
    >
      <StatusDot :tone="r.pr.tone" />
      <span class="who">
        <span class="title">{{ r.title }}</span>
        <span class="sub"
          ><span class="mono">{{ r.u.unit.metadata.name }}</span
          ><template v-if="r.meta"> · {{ r.meta }}</template></span
        >
      </span>
      <Sparkline :values="sparks[r.u.id] ?? null" :tone="r.tone" />
      <span class="state" :class="`state-${r.pr.tone}`">{{ t(r.pr.label) }}</span>
    </RouterLink>
  </Card>
</template>

<style scoped>
.menu {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-3);
  cursor: pointer;
  transition:
    color var(--ease),
    background var(--ease);
}
.menu:hover {
  color: var(--text);
  background: var(--hover);
}
.row {
  display: grid;
  grid-template-columns: 8px minmax(0, 1fr) 96px minmax(64px, auto);
  align-items: center;
  gap: 14px;
  padding: 12px 20px;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
  transition: background var(--ease);
}
.row:hover {
  background: var(--hover);
  text-decoration: none;
}
.fill-warn,
.fill-warn:hover {
  background: var(--warn-soft);
}
.fill-danger,
.fill-danger:hover {
  background: var(--danger-soft);
}
.row:first-of-type {
  border-top: 0;
}
.who {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.title {
  overflow: hidden;
  font-weight: 500;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.sub {
  overflow: hidden;
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
  text-overflow: ellipsis;
}
.state {
  font-size: var(--fs-xs);
  text-align: right;
  white-space: nowrap;
  color: var(--text-2);
}
.state-warn {
  color: var(--warn);
}
.state-danger {
  color: var(--danger);
}
.state-busy {
  color: var(--busy);
}
.state-muted,
.state-unknown {
  color: var(--text-3);
}
@media (max-width: 767px) {
  .row {
    grid-template-columns: 8px minmax(0, 1fr) 56px auto;
    gap: 12px;
    min-height: 56px;
    padding: 8px 16px;
  }
}
</style>
