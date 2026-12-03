<script setup lang="ts">
// "未纳管": objects providers know about that no unit manages. Columns
// come from each object's attributes (no per-provider code); rows can be
// adopted or ignored one by one or in a batch; the ignore list is folded
// at the bottom. Updated by discovered.changed, never polled.
import { NButton, NCheckbox, NCollapse, NCollapseItem, NDataTable, NTag, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { computed, h, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'

import { api } from '@/api/client'
import type { Discovered } from '@/api/types'
import AdoptDialog from '@/components/AdoptDialog.vue'
import ObjectJobDialog from '@/components/ObjectJobDialog.vue'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { useNarrow, usePhone } from '@/composables/useNarrow'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import { useDiscoveryStore } from '@/stores/discovery'
import Card from '@/ui/Card.vue'
import PageHead from '@/ui/PageHead.vue'
import { errorMessage } from '@/utils/errors'
import { formatTime } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'
import { phaseTone } from '@/status/present'
import { remPx } from '@/utils/rem'

const store = useDiscoveryStore()
// Phones get cards (like the unit list); below 1280px only the main
// attribute columns are shown (the rest stay in the tooltip-free detail).
const narrow = usePhone()
const compact = useNarrow('(max-width: 79.9375em)')
const message = useMessage()
const route = useRoute()
const { t, te } = useI18n()

const provider = computed(() => (typeof route.query.provider === 'string' ? route.query.provider : ''))
const rows = computed(() => store.items.filter((d) => !provider.value || d.provider === provider.value))
// Pages of the inbox (SPEC-0010): the store holds every object (the API
// returns them all without paging parameters), so the list is paged here.
const { page, size, offset, go, setSize, clamp } = usePager('inbox')
const pageRows = computed(() => rows.value.slice(offset.value, offset.value + size.value))
watch(
  () => rows.value.length,
  (n) => {
    if (store.inbox) clamp(n)
  },
)
const key = (d: { provider: string; name: string }) => `${d.provider}/${d.name}`

// Attribute columns: the union of the keys present, known ones first.
// "state" repeats the phase column in the provider's own words.
const preferred = [
  'image',
  'restart_policy',
  'ports',
  'log_driver',
  'scope',
  'unit_file_state',
  'restart',
  'exec_start',
]
const attrKeys = computed(() => {
  const seen = new Set<string>()
  for (const d of rows.value) for (const k of Object.keys(d.attributes ?? {})) if (k !== 'state') seen.add(k)
  const known = preferred.filter((k) => seen.has(k))
  const rest = [...seen].filter((k) => !preferred.includes(k)).sort()
  return [...known, ...rest]
})
// The first two attribute columns always show; the others only on wide
// screens, so the actions never get squeezed.
const mainKeys = computed(() => attrKeys.value.slice(0, 2))
const shownKeys = computed(() => (compact.value ? mainKeys.value : attrKeys.value))
const attrLabel = (k: string) => (te(`inbox.attr.${k}`) ? t(`inbox.attr.${k}`) : k)
const providerLabel = (p: string) => (te(`providerKind.${p}`) ? t(`providerKind.${p}`) : p)

const selected = ref(new Set<string>())
const selectedItems = computed(() => rows.value.filter((d) => selected.value.has(key(d))))
function toggle(d: Discovered, on: boolean): void {
  const s = new Set(selected.value)
  if (on) s.add(key(d))
  else s.delete(key(d))
  selected.value = s
}
// "Select all" is the page shown; a selection made on other pages stays.
const allSelected = computed(
  () => pageRows.value.length > 0 && pageRows.value.every((d) => selected.value.has(key(d))),
)
function toggleAll(on: boolean): void {
  const s = new Set(selected.value)
  for (const d of pageRows.value) {
    if (on) s.add(key(d))
    else s.delete(key(d))
  }
  selected.value = s
}

const adopting = ref<Discovered | null>(null)
const showAdopt = ref(false)
function openAdopt(d: Discovered): void {
  adopting.value = d
  showAdopt.value = true
}

const batchAction = ref<'adopt' | 'ignore'>('adopt')
const batchItems = ref<Discovered[]>([])
const showBatch = ref(false)
function openBatch(action: 'adopt' | 'ignore'): void {
  batchAction.value = action
  batchItems.value = selectedItems.value
  showBatch.value = true
}

async function ignore(d: { provider: string; name: string }): Promise<void> {
  try {
    await api.ignore({ provider: d.provider, name: d.name })
    message.success(t('inbox.ignoredDone', { name: d.name }))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}
async function unignore(d: { provider: string; name: string }): Promise<void> {
  try {
    await api.unignore({ provider: d.provider, name: d.name })
    message.success(t('inbox.unignoredDone', { name: d.name }))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  }
}

// Table rules as in the unit list: no breaks inside words (cells are one
// line and end in "…" with the full value in a tooltip), headers on one
// line, full button labels in a column pinned to the right.
const columns = computed<DataTableColumns<Discovered>>(() => [
  {
    key: 'select',
    width: remPx(2.5),
    title: () =>
      h(NCheckbox, {
        checked: allSelected.value,
        'onUpdate:checked': (v: boolean) => toggleAll(v),
        'data-select-all': '',
      }),
    render: (d) =>
      h(NCheckbox, {
        checked: selected.value.has(key(d)),
        'onUpdate:checked': (v: boolean) => toggle(d, v),
        'data-select': d.name,
      }),
  },
  {
    key: 'name',
    title: t('inbox.name'),
    minWidth: remPx(12.5),
    // Below 1280px names wrap onto (at most) two lines instead of being
    // cut; the column then keeps its full width rather than giving it to
    // the attribute columns.
    ...(compact.value ? { width: remPx(13.75) } : {}),
    ellipsis: compact.value ? false : { tooltip: true },
    render: (d) =>
      h(
        'span',
        {
          class: compact.value ? 'mono strong name-wrap' : 'mono strong',
          title: d.name,
          'data-inbox-row': d.name,
        },
        d.name,
      ),
  },
  { key: 'provider', title: t('inbox.source'), width: remPx(4.75), render: (d) => providerLabel(d.provider) },
  {
    key: 'phase',
    title: t('inbox.state'),
    width: remPx(5.25),
    render: (d) =>
      h(
        'span',
        { class: `tone-${phaseTone[d.phase]}` },
        te(`phase.${d.phase}`) ? t(`phase.${d.phase}`) : d.phase,
      ),
  },
  ...shownKeys.value.map((k) => ({
    key: `attr:${k}`,
    title: attrLabel(k),
    minWidth: k === 'image' || k === 'exec_start' ? 150 : 110,
    ellipsis: { tooltip: true },
    render: (d: Discovered) =>
      h('span', { class: 'mono small', 'data-attr-cell': k }, d.attributes?.[k] ?? ''),
  })),
  {
    key: 'actions',
    title: '',
    width: remPx(10.75),
    fixed: 'right' as const,
    render: (d) =>
      h('div', { class: 'row-actions' }, [
        h(NButton, { size: 'small', onClick: () => openAdopt(d), 'data-adopt': d.name }, () =>
          t('inbox.adopt'),
        ),
        h(
          NButton,
          { size: 'small', quaternary: true, onClick: () => void ignore(d), 'data-ignore': d.name },
          () => t('inbox.ignore'),
        ),
      ]),
  },
])
const scrollX = computed(
  () =>
    40 +
    200 +
    76 +
    84 +
    shownKeys.value.reduce((n, k) => n + (k === 'image' || k === 'exec_start' ? 150 : 110), 0) +
    172,
)

onMounted(() => void store.load())
</script>

<template>
  <div class="inbox" data-inbox>
    <PageHead :crumb="navCrumb(t, 'inbox')" :title="t('inbox.title')" :summary="t('inbox.intro')" />

    <Card v-for="p in store.unavailable" :key="p.provider" tone="warn" :data-inbox-unavailable="p.provider">
      <div class="notice">
        <p>
          {{
            t('inbox.unavailable', {
              provider: providerLabel(p.provider),
              reason: statusReasonText(p, t, te),
            })
          }}
        </p>
        <p class="tone-muted">{{ t('inbox.unavailableHint') }}</p>
      </div>
    </Card>

    <div v-if="selected.size > 0" class="batch-bar" data-inbox-batch>
      <NButton size="small" type="primary" data-adopt-selected @click="openBatch('adopt')">{{
        t('inbox.adoptSelected', { count: selectedItems.length })
      }}</NButton>
      <NButton size="small" data-ignore-selected @click="openBatch('ignore')">{{
        t('inbox.ignoreSelected', { count: selectedItems.length })
      }}</NButton>
    </div>

    <StateView
      :loading="store.loading && !store.inbox"
      :error="store.error"
      :empty="!!store.inbox && rows.length === 0"
      :empty-text="store.unavailable.length ? t('inbox.unavailableEmpty') : t('inbox.empty')"
      @retry="store.load()"
    >
      <!-- Phones: one line per object (name, state, main attributes, actions). -->
      <Card v-if="narrow" class="cards">
        <div v-for="d in pageRows" :key="key(d)" class="card" :data-inbox-card="d.name">
          <div class="card-head">
            <NCheckbox
              :checked="selected.has(key(d))"
              :data-select="d.name"
              @update:checked="(v: boolean) => toggle(d, v)"
            />
            <span class="mono strong one-line" :title="d.name" :data-inbox-row="d.name">{{ d.name }}</span>
            <span class="state" :class="`tone-${phaseTone[d.phase]}`">{{
              te(`phase.${d.phase}`) ? t(`phase.${d.phase}`) : d.phase
            }}</span>
          </div>
          <div v-for="k in mainKeys" :key="k" class="card-attr">
            <span class="tone-muted label">{{ attrLabel(k) }}</span>
            <span class="mono one-line" :title="d.attributes?.[k]" :data-attr-cell="k">{{
              d.attributes?.[k]
            }}</span>
          </div>
          <div class="card-actions">
            <NButton :data-adopt="d.name" @click="openAdopt(d)">{{ t('inbox.adopt') }}</NButton>
            <NButton quaternary :data-ignore="d.name" @click="ignore(d)">{{ t('inbox.ignore') }}</NButton>
          </div>
        </div>
      </Card>
      <Card v-else class="table">
        <NDataTable
          :columns="columns"
          :data="pageRows"
          :row-key="key"
          size="small"
          :scroll-x="scrollX"
          :bordered="false"
          class="inbox-table"
        />
      </Card>
      <Pager :total="rows.length" :page="page" :size="size" @go="go" @size="setSize" />
    </StateView>
    <p v-if="store.inbox && rows.length === 0 && !store.unavailable.length" class="tone-muted">
      {{ t('inbox.emptyHint') }}
    </p>

    <Card data-inbox-ignored>
      <NCollapse class="ignored">
        <NCollapseItem :title="t('inbox.ignored', { count: store.ignored.length })" name="ignored">
          <p v-if="store.ignored.length === 0" class="tone-muted">{{ t('inbox.ignoredEmpty') }}</p>
          <div v-for="o in store.ignored" :key="key(o)" class="ignored-row" :data-ignored-row="o.name">
            <span class="mono">{{ o.name }}</span>
            <NTag size="tiny" :bordered="false">{{ providerLabel(o.provider) }}</NTag>
            <span class="tone-muted small">{{
              t('inbox.ignoredAt', { time: formatTime(o.ignored_at) })
            }}</span>
            <span v-if="!o.present" class="tone-muted small">{{ t('inbox.notPresent') }}</span>
            <span class="spacer" />
            <NButton size="tiny" :data-unignore="o.name" @click="unignore(o)">{{
              t('inbox.unignore')
            }}</NButton>
          </div>
        </NCollapseItem>
      </NCollapse>
    </Card>

    <AdoptDialog
      v-model:show="showAdopt"
      :item="adopting"
      @adopted="(n: string) => message.success(t('inbox.adoptedDone', { name: n }))"
    />
    <ObjectJobDialog
      v-model:show="showBatch"
      :action="batchAction"
      :items="batchItems"
      @done="selected = new Set()"
    />
  </div>
</template>

<style scoped>
.inbox {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.notice {
  padding: 0.875rem 1.25rem;
  font-size: var(--fs-sm);
}
.notice p {
  margin: 0;
}
.batch-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
}
:deep(.row-actions) {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  white-space: nowrap;
}
.table :deep(.n-data-table-th) {
  height: 2.5rem;
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.table :deep(.n-data-table-td) {
  height: 3.25rem;
  padding: 0.5rem 0.75rem;
  word-break: normal;
  overflow-wrap: normal;
}
.strong {
  font-weight: 600;
}
:deep(.name-wrap) {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  white-space: normal;
  overflow-wrap: anywhere;
}
.one-line {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.card {
  padding: 0.75rem 1rem;
  border-top: 1px solid var(--line);
}
.card:first-child {
  border-top: 0;
}
.card-head {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}
.card-head .one-line {
  flex: 1;
}
.state {
  white-space: nowrap;
  font-size: var(--fs-sm);
}
.card-attr {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.25rem;
  font-size: var(--fs-sm);
}
.card-attr .label {
  flex: none;
  white-space: nowrap;
}
.card-actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.625rem;
}
.card-actions > * {
  flex: 1;
  height: 2.5rem;
}
.small {
  font-size: var(--fs-xs);
}
.ignored {
  padding: 0 0.75rem;
}
.ignored-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  padding: 0.375rem 0;
}
.spacer {
  flex: 1;
}
</style>
