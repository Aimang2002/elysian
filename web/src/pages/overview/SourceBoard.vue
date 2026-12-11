<script setup lang="ts">
// One source board (DOCKER, PROC, ...): the units of one provider, drawn
// from that provider's own `display` (code and title come from the server).
// Each row is a UnitLine: dot, title with "name · meta", the near-hour CPU
// curve and the state word.
import { EllipsisHorizontal } from '@vicons/ionicons5'
import { NDropdown, NIcon } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { BatchAction, UnitView } from '@/api/types'
import UnitLine from '@/components/UnitLine.vue'
import { present } from '@/status/present'
import type { BoardDisplay } from '@/stores/meta'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'

const props = defineProps<{
  display: BoardDisplay
  units: UnitView[]
  /** Near-hour CPU curves by unit id. */
  sparks: Record<string, ReadonlyArray<number | null>>
  now: number
}>()
const emit = defineEmits<{ batch: [action: BatchAction, ids: string[]] }>()
const { t } = useI18n()

const states = computed(() => props.units.map((u) => present(u)))

const summary = computed(() => {
  const counts = { attention: 0, unknown: 0, busy: 0 }
  for (const p of states.value) {
    if (p.group === 'attention') counts.attention++
    else if (p.group === 'unknown') counts.unknown++
    else if (p.group === 'busy') counts.busy++
  }
  const what = counts.attention
    ? t('overview.board.attention', { count: counts.attention })
    : counts.unknown
      ? t('overview.board.unknown', { count: counts.unknown })
      : counts.busy
        ? t('overview.board.busy', { count: counts.busy })
        : t('overview.board.allOk')
  return `${t('overview.board.count', { count: props.units.length })} · ${what}`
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
          <NIcon :component="EllipsisHorizontal" size="1.125rem" />
        </button>
      </NDropdown>
    </CardHead>
    <div class="rows">
      <UnitLine
        v-for="u in units"
        :key="u.id"
        :unit="u"
        :spark="sparks[u.id] ?? null"
        :now="now"
        class="in-board"
      />
    </div>
  </Card>
</template>

<style scoped>
.menu {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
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
.board :deep(.in-board:first-of-type) {
  border-top: 0;
}
.board {
  display: flex;
  flex-direction: column;
}
.rows {
  flex: 1 1 auto;
  min-height: 0;
}
/* Desktop: a board shows about five and a half rows and scrolls the rest, so a long
   board does not leave a hole beside a short one. Phones show every row. */
@media (min-width: 48em) {
  .board {
    max-height: 25.5rem;
  }
  .rows {
    overflow-y: auto;
    scrollbar-width: thin;
  }
}
</style>
