<script setup lang="ts">
// The status card: the verdict on the left (eyebrow, sentence, explanation)
// and the readouts on the right. Each readout opens the service list with
// the matching filter. 进行中 only appears while something is in progress.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import type { Group, Tone } from '@/status/present'
import Card from '@/ui/Card.vue'
import Eyebrow from '@/ui/Eyebrow.vue'
import Readout from '@/ui/Readout.vue'
import RingChart from '@/ui/RingChart.vue'

import type { Verdict } from './verdict'

const props = defineProps<{
  verdict: Verdict
  /** The verdict sentence, already translated. */
  sentence: string
  /** One line under the sentence; may contain several sources. */
  explain: string
  counts: Record<Group, number>
  /** Firing, not yet acknowledged alerts; 0 hides the link. */
  alerts?: number
}>()
const { t } = useI18n()

const readouts = computed(() => {
  const c = props.counts
  const list: Array<{ group: Group; tone: Tone; number: 'default' | 'warn' | 'dim' }> = [
    { group: 'ok', tone: 'ok', number: 'default' },
    { group: 'attention', tone: 'warn', number: c.attention > 0 ? 'warn' : 'default' },
    { group: 'held', tone: 'muted', number: 'default' },
    { group: 'unknown', tone: 'unknown', number: c.unknown > 0 ? 'default' : 'dim' },
  ]
  if (c.busy > 0) list.push({ group: 'busy', tone: 'busy', number: 'default' })
  return list
})

// The ring (SPEC-0022): the readouts as shares, in the readouts' tones.
// Unknown is drawn darker than its dot so it stands out from the track.
const TONE_COLOR: Record<Tone, string> = {
  ok: 'var(--ok)',
  warn: 'var(--warn)',
  danger: 'var(--danger)',
  busy: 'var(--busy)',
  muted: 'var(--muted)',
  unknown: 'var(--line-strong)',
}
const total = computed(() => readouts.value.reduce((a, r) => a + props.counts[r.group], 0))
const segments = computed(() =>
  readouts.value.map((r) => ({
    key: r.group,
    label: t(`present.group.${r.group}`),
    value: props.counts[r.group],
    color: TONE_COLOR[r.tone],
    text: String(props.counts[r.group]),
  })),
)
</script>

<template>
  <Card :aria-label="t('overview.statusLabel')" class="status" data-status-card :data-verdict="verdict.kind">
    <RingChart
      v-if="total > 0"
      class="ring"
      :segments="segments"
      :label="t('overview.statusLabel')"
      :center="String(total)"
      data-status-ring
    />
    <div class="verdict">
      <Eyebrow :tone="verdict.tone" class="eyebrow">{{ verdict.eyebrow }}</Eyebrow>
      <span class="sentence" data-sentence>{{ sentence }}</span>
      <span v-if="explain" class="explain" :class="{ keep: verdict.kind === 'degraded' }"
        ><slot name="explain">{{ explain }}</slot></span
      >
      <RouterLink v-if="(alerts ?? 0) > 0" :to="{ name: 'alerts' }" class="alerts" data-status-alerts>{{
        t('alerts.statusLink', { n: alerts })
      }}</RouterLink>
    </div>
    <div class="readouts" :style="{ '--cols': readouts.length }">
      <Readout
        v-for="r in readouts"
        :key="r.group"
        :label="t(`present.group.${r.group}`)"
        :short-label="t(`present.groupShort.${r.group}`)"
        :value="counts[r.group]"
        :tone="r.tone"
        :number-tone="r.number"
        :to="{ name: 'units', query: { sync: r.group } }"
        :data-readout="r.group"
      />
    </div>
  </Card>
</template>

<style scoped>
.status {
  display: flex;
  flex-wrap: wrap;
  align-items: stretch;
}
.ring {
  align-self: center;
  width: 5.5rem;
  margin-left: 1.5rem;
}
.verdict {
  display: flex;
  flex: 1 1 20rem;
  flex-direction: column;
  justify-content: center;
  gap: 0.625rem;
  min-width: 0;
  padding: 1.375rem 1.5rem;
}
.eyebrow {
  letter-spacing: 0.24em;
}
.sentence {
  font-size: var(--fs-xl);
  font-weight: 600;
  line-height: 1.3;
}
.explain {
  font-size: var(--fs-sm);
  color: var(--text-2);
}
.alerts {
  align-self: flex-start;
  padding: 2px 0.625rem;
  border: 1px solid var(--danger-line);
  border-radius: var(--r-pill);
  background: var(--danger-soft);
  color: var(--danger);
  font-size: var(--fs-sm);
  font-weight: 600;
  text-decoration: none;
}
.alerts:hover {
  text-decoration: underline;
}
.readouts {
  display: grid;
  flex: 2 1 26.25rem;
  grid-template-columns: repeat(var(--cols, 4), minmax(0, 1fr));
}
@media (max-width: 47.9375em) {
  /* The phone keeps the card compact: the readouts carry the numbers. */
  .ring {
    display: none;
  }
  .verdict {
    flex-basis: 100%;
    gap: 0.375rem;
    padding: 1rem 1rem 0.875rem;
  }
  .eyebrow {
    font-size: var(--fs-mono-xs);
    letter-spacing: 0.22em;
  }
  .sentence {
    font-size: var(--fs-lg);
  }
  /* The phone keeps the card compact: the sentence says it. */
  .explain:not(.keep) {
    display: none;
  }
  .explain {
    font-size: var(--fs-xs);
  }
  .readouts {
    flex-basis: 100%;
    border-top: 1px solid var(--line);
  }
  .readouts > :first-child {
    border-left-color: transparent;
  }
}
</style>
