<script setup lang="ts">
// Facts every unit has, whatever its provider. What the readout strip of
// the page already shows (state, uptime, pid, restarts, boot) is not
// repeated here.
import { NCollapse, NCollapseItem } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import FactList, { type Fact } from '@/ui/FactList.vue'
import { formatTime, relativeTime } from '@/utils/format'
import { statusReasonText } from '@/utils/messages'

const props = defineProps<{ unit: UnitView }>()
const { t, te } = useI18n()
const s = computed(() => props.unit.status)
const reason = computed(() => statusReasonText(s.value, t, te))
// The server's English detail, only behind a disclosure on this page.
const technical = computed(() =>
  [s.value.message, s.value.reason_params?.detail].filter((x, i, a) => x && a.indexOf(x) === i).join('\n'),
)

const exitText = computed(() => {
  const e = s.value.exit
  if (!e) return ''
  if (e.reason === 'exited') return t('detail.exit.exited', { code: e.code ?? '?' })
  if (e.reason === 'signaled') return t('detail.exit.signaled', { signal: e.signal ?? '?' })
  return t('detail.exit.unknown')
})

const rows = computed<Fact[]>(() => {
  const out: Fact[] = [
    {
      key: 'autoRepair',
      label: t('detail.facts.autoRepair'),
      value: props.unit.auto_repair ? t('common.yes') : t('common.no'),
      mono: false,
    },
  ]
  if (s.value.adopted)
    out.push({
      key: 'adopted',
      label: t('detail.facts.adopted'),
      value: t('detail.facts.adoptedYes'),
      mono: false,
    })
  if (s.value.next_restart_at)
    out.push({
      key: 'nextRestart',
      label: t('detail.facts.nextRestart'),
      value: t('time.withRelative', {
        time: formatTime(s.value.next_restart_at),
        relative: relativeTime(s.value.next_restart_at),
      }),
      mono: false,
    })
  if (exitText.value)
    out.push({ key: 'lastExit', label: t('detail.facts.lastExit'), value: exitText.value, mono: false })
  if (s.value.health_message)
    out.push({ key: 'health', label: t('detail.facts.health'), value: s.value.health_message, mono: false })
  if (!reason.value && s.value.message)
    out.push({ key: 'message', label: t('detail.facts.message'), value: s.value.message, mono: false })
  return out
})
</script>

<template>
  <FactList :rows="rows">
    <div v-if="reason" class="reason">
      <span class="k">{{ t('detail.facts.reason') }}</span>
      <span class="why">
        <span data-status-reason>{{ reason }}</span>
        <NCollapse v-if="technical" class="tech">
          <NCollapseItem :title="t('detail.facts.technical')" name="tech">
            <pre class="mono tech-text" data-technical>{{ technical }}</pre>
          </NCollapseItem>
        </NCollapse>
      </span>
    </div>
  </FactList>
</template>

<style scoped>
.reason {
  display: grid;
  grid-template-columns: 5.25rem minmax(0, 1fr);
  gap: 0.625rem;
  padding: 0.6875rem 0;
  border-bottom: 1px solid var(--line);
  font-size: var(--fs-sm);
}
.k {
  color: var(--text-3);
}
.why {
  min-width: 0;
  overflow-wrap: anywhere;
}
.tech {
  margin-top: 0.25rem;
}
.tech-text {
  margin: 0;
  white-space: pre-wrap;
  font-size: var(--fs-xs);
}
</style>
