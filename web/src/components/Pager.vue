<script setup lang="ts">
// The pager of every long list (SPEC-0010 3.2): "共 N 条 · 第 x / y 页", first,
// previous, the page numbers (two on each side of the current one, ellipses
// between), next, last, a jump box and the page size (20, 50, 100). On a
// phone: previous · x / y · next and the jump box. Nothing when there is only
// one page. State lives in the address bar (composables/usePager).
import { NButton, NInput, NSelect } from 'naive-ui'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { usePhone } from '@/composables/useNarrow'
import { PAGE_SIZES, pageCount, pageItems } from '@/utils/pager'

const props = defineProps<{ total: number; page: number; size: number }>()
const emit = defineEmits<{ go: [page: number]; size: [size: number] }>()
const { t } = useI18n()
const phone = usePhone()

const pages = computed(() => pageCount(props.total, props.size))
const items = computed(() => pageItems(props.page, pages.value))
const sizes = computed(() => PAGE_SIZES.map((n) => ({ label: t('pager.size', { n }), value: n })))
const jump = ref('')
/** Symbols, not words: the buttons carry their names as aria-label. */
const MARK = { first: '«', prev: '‹', next: '›', last: '»', gap: '…' }

function to(p: number): void {
  const n = Math.min(Math.max(1, Math.trunc(p)), pages.value)
  if (n !== props.page) emit('go', n)
}
function submitJump(): void {
  const n = Number(jump.value)
  jump.value = ''
  if (Number.isFinite(n) && n >= 1) to(n)
}
</script>

<template>
  <nav
    v-if="total > PAGE_SIZES[0]"
    class="pager"
    :class="{ phone }"
    :aria-label="t('pager.label')"
    data-pager
  >
    <span v-if="!phone" class="summary" data-pager-summary>{{
      t('pager.summary', { total, page, pages })
    }}</span>
    <div class="buttons">
      <NButton
        v-if="!phone"
        size="small"
        quaternary
        :disabled="page <= 1"
        :aria-label="t('pager.first')"
        data-pager-first
        @click="to(1)"
        >{{ MARK.first }}</NButton
      >
      <NButton
        size="small"
        quaternary
        :disabled="page <= 1"
        :aria-label="t('pager.prev')"
        data-pager-prev
        @click="to(page - 1)"
        >{{ phone ? t('pager.prev') : MARK.prev }}</NButton
      >
      <template v-if="!phone">
        <template v-for="(it, i) in items" :key="it === 'gap' ? `gap${i}` : it">
          <span v-if="it === 'gap'" class="gap" aria-hidden="true">{{ MARK.gap }}</span>
          <NButton
            v-else
            size="small"
            :quaternary="it !== page"
            :secondary="it === page"
            class="num mono"
            :aria-label="t('pager.pageN', { n: it })"
            :aria-current="it === page ? 'page' : undefined"
            :data-pager-page="it"
            @click="to(it)"
            >{{ it }}</NButton
          >
        </template>
      </template>
      <span v-else class="where mono" data-pager-summary>{{ t('pager.where', { page, pages }) }}</span>
      <NButton
        size="small"
        quaternary
        :disabled="page >= pages"
        :aria-label="t('pager.next')"
        data-pager-next
        @click="to(page + 1)"
        >{{ phone ? t('pager.next') : MARK.next }}</NButton
      >
      <NButton
        v-if="!phone"
        size="small"
        quaternary
        :disabled="page >= pages"
        :aria-label="t('pager.last')"
        data-pager-last
        @click="to(pages)"
        >{{ MARK.last }}</NButton
      >
    </div>
    <form class="jump" @submit.prevent="submitJump">
      <NInput
        v-model:value="jump"
        size="small"
        class="jump-box"
        :placeholder="t('pager.jumpPlaceholder')"
        :input-props="{ inputmode: 'numeric', 'aria-label': t('pager.jump') }"
        data-pager-jump
      />
      <NButton size="small" attr-type="submit" data-pager-jump-go>{{ t('pager.go') }}</NButton>
    </form>
    <NSelect
      v-if="!phone"
      size="small"
      class="size"
      :value="size"
      :options="sizes"
      :aria-label="t('pager.sizeLabel')"
      data-pager-size
      @update:value="(v: number) => emit('size', v)"
    />
  </nav>
</template>

<style scoped>
.pager {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem 1rem;
  padding: 0.75rem 1rem;
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.summary {
  font-variant-numeric: tabular-nums;
}
.buttons {
  display: flex;
  align-items: center;
  gap: 0.25rem;
}
.num {
  min-width: 2rem;
  font-variant-numeric: tabular-nums;
}
.gap {
  padding: 0 0.25rem;
  color: var(--text-3);
}
.jump {
  display: flex;
  align-items: center;
  gap: 0.375rem;
}
.jump-box {
  width: 4.5rem;
}
.size {
  width: 7rem;
}
.where {
  padding: 0 0.5rem;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.pager.phone {
  justify-content: space-between;
  gap: 0.5rem;
  padding: 0.75rem;
}
.pager.phone .buttons {
  flex: 1 1 auto;
  justify-content: space-between;
  min-width: 0;
}
.pager.phone .buttons :deep(.n-button) {
  min-height: 2.75rem;
}
</style>
