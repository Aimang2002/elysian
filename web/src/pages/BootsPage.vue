<script setup lang="ts">
// Every boot session, newest first, with its conclusion.
import { NButton, NDataTable, NTag, type DataTableColumns } from 'naive-ui'
import { computed, h, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { api } from '@/api/client'
import type { BootSession } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useNarrow } from '@/composables/useNarrow'
import { formatDuration, formatTime } from '@/utils/format'

const { t } = useI18n()
const narrow = useNarrow()
const items = ref<BootSession[]>([])
const next = ref<string | undefined>()
const loading = ref(true)
const error = ref<unknown>(null)

async function load(): Promise<void> {
  try {
    const page = await api.listBoots()
    items.value = page.items
    next.value = page.next_cursor
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}
async function more(): Promise<void> {
  const page = await api.listBoots(next.value)
  items.value = [...items.value, ...page.items]
  next.value = page.next_cursor
}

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
    width: 200,
    render: (b) =>
      h('span', { class: 'when' }, [
        h(RouterLink, { to: { name: 'boot', params: { id: b.id } }, 'data-boot-link': b.id }, () =>
          formatTime(b.started_at),
        ),
        b.simulated
          ? h(NTag, { size: 'tiny', bordered: false, style: 'margin-left:6px' }, () => t('bootRec.simulated'))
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
  <div class="page">
    <h1 class="title">{{ t('bootRec.title') }}</h1>
    <StateView
      :loading="loading"
      :error="error"
      :empty="!loading && items.length === 0"
      :empty-text="t('bootRec.empty')"
      @retry="load"
    >
      <div v-if="narrow" class="cards">
        <RouterLink
          v-for="b in items"
          :key="b.id"
          :to="{ name: 'boot', params: { id: b.id } }"
          class="card"
          :data-boot-link="b.id"
        >
          <span>{{ formatTime(b.started_at) }}</span>
          <NTag v-if="b.simulated" size="tiny" :bordered="false">{{ t('bootRec.simulated') }}</NTag>
          <NTag size="small" :type="result(b).tone" :bordered="false">{{ result(b).text }}</NTag>
        </RouterLink>
      </div>
      <NDataTable v-else :columns="columns" :data="items" :row-key="(b: BootSession) => b.id" size="small" />
      <NButton v-if="next" size="small" class="more" @click="more">{{ t('common.loadMore') }}</NButton>
    </StateView>
  </div>
</template>

<style scoped>
.title {
  font-size: 20px;
  margin: 0 0 12px;
}
.cards {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.card {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--ops-border);
  background: var(--ops-surface);
  color: inherit;
}
.more {
  margin-top: 12px;
}
:deep(.when) {
  white-space: nowrap;
}
</style>
