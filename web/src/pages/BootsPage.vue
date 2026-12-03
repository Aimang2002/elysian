<script setup lang="ts">
// Every boot session, newest first, with its conclusion.
import { NDataTable, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { BootSession } from '@/api/types'
import Pager from '@/components/Pager.vue'
import StateView from '@/components/StateView.vue'
import { usePhone } from '@/composables/useNarrow'
import { usePager } from '@/composables/usePager'
import { navCrumb } from '@/shell/nav'
import Card from '@/ui/Card.vue'
import PageHead from '@/ui/PageHead.vue'
import { formatDuration, formatTime } from '@/utils/format'
import { remPx } from '@/utils/rem'

const { t } = useI18n()
const narrow = usePhone()
const items = ref<BootSession[]>([])
const total = ref(0)
const { page, size, offset, go, setSize, clamp } = usePager('boots')
const loading = ref(true)
const error = ref<unknown>(null)

async function load(): Promise<void> {
  try {
    const res = await api.listBoots({ offset: offset.value, limit: size.value })
    items.value = res.items
    total.value = res.total
    clamp(res.total)
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
watch([offset, size], () => void load())

function result(b: BootSession): { text: string; tone: 'success' | 'error' | 'info' | 'default' } {
  if (!b.settled_at) {
    const p = b.progress ?? { ready: 0, total: 0 }
    return { text: t('bootRec.inProgress', { ready: p.ready ?? 0, total: p.total ?? 0 }), tone: 'info' }
  }
  const s = b.summary
  if (!s || s.total === 0) return { text: t('bootRec.noUnits'), tone: 'default' }
  if (s.not_ready > 0) return { text: t('bootRec.notReady', { count: s.not_ready }), tone: 'error' }
  return {
    text: t('bootRec.allReady', { total: s.total, duration: formatDuration(s.duration_seconds) }),
    tone: 'success',
  }
}

const columns = computed<DataTableColumns<BootSession>>(() => [
  {
    title: t('bootRec.started'),
    key: 'started_at',
    width: remPx(13.75),
    render: (b) =>
      h('span', { class: 'when' }, [
        h(RouterLink, { to: { name: 'boot', params: { id: b.id } }, 'data-boot-link': b.id }, () =>
          formatTime(b.started_at),
        ),
        b.simulated
          ? h(NTag, { size: 'tiny', bordered: false, style: 'margin-left:0.375rem' }, () =>
              t('bootRec.simulated'),
            )
          : null,
      ]),
  },
  {
    title: t('bootRec.result'),
    key: 'result',
    render: (b) => {
      const r = result(b)
      return h(NTag, { size: 'small', type: r.tone, bordered: false }, () => r.text)
    },
  },
])

onMounted(load)
</script>

<template>
  <div class="boots">
    <PageHead :crumb="navCrumb(t, 'boots')" :title="t('bootRec.title')" :summary="t('bootRec.intro')" />
    <StateView
      :loading="loading"
      :error="error"
      :empty="!loading && items.length === 0"
      :empty-text="t('bootRec.empty')"
      @retry="load"
    >
      <Card v-if="narrow" class="lines">
        <RouterLink
          v-for="b in items"
          :key="b.id"
          :to="{ name: 'boot', params: { id: b.id } }"
          class="line"
          :data-boot-link="b.id"
        >
          <span class="when">{{ formatTime(b.started_at) }}</span>
          <NTag v-if="b.simulated" size="tiny" :bordered="false">{{ t('bootRec.simulated') }}</NTag>
          <NTag size="small" :type="result(b).tone" :bordered="false">{{ result(b).text }}</NTag>
        </RouterLink>
      </Card>
      <Card v-else class="table">
        <NDataTable
          :columns="columns"
          :data="items"
          :row-key="(b: BootSession) => b.id"
          size="small"
          :bordered="false"
        />
      </Card>
      <Pager :total="total" :page="page" :size="size" @go="go" @size="setSize" />
    </StateView>
  </div>
</template>

<style scoped>
.boots {
  display: flex;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.table :deep(.n-data-table-th) {
  height: 2.5rem;
  font-size: var(--fs-xs);
}
.table :deep(.n-data-table-td) {
  height: 3.25rem;
  padding: 0.5rem 0.75rem;
}
.line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem 0.625rem;
  min-height: 3.5rem;
  padding: 0.625rem 1rem;
  border-top: 1px solid var(--line);
  color: var(--text);
  text-decoration: none;
}
.line:first-of-type {
  border-top: 0;
}
.line:hover {
  background: var(--hover);
  text-decoration: none;
}
:deep(.when) {
  white-space: nowrap;
}
</style>
