<script setup lang="ts">
// What a start or stop plan reaches beyond the units asked for (SPEC-0005
// 3.2): the units added because of dependencies, and the warnings about
// dependencies that stay out. Both come from the server's dry-run plan.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { Job } from '@/api/types'
import Notice from '@/ui/Notice.vue'
import { planWarningText } from '@/utils/messages'

const props = withDefaults(
  defineProps<{ job: Job | null; unitName?: (name: string) => string; showAdded?: boolean }>(),
  { unitName: undefined, showAdded: true },
)
const { t, te } = useI18n()
const name = (n: string) => props.unitName?.(n) ?? n

const added = computed(() => {
  const out: { name: string; why: string }[] = []
  for (const layer of props.job?.plan?.layers ?? [])
    for (const s of layer)
      if (s.added && s.unit) out.push({ name: s.unit.split('/').pop() ?? s.unit, why: s.added })
  return out
})
const warnings = computed(() => props.job?.plan?.warnings ?? [])
</script>

<template>
  <div v-if="(showAdded && added.length) || warnings.length" class="plan-notes" data-plan-notes>
    <p v-if="showAdded && added.length" class="added" data-plan-added>
      {{ t(`plan.added.${added[0]!.why}`, { units: added.map((a) => name(a.name)).join('、') }) }}
    </p>
    <Notice v-if="warnings.length" tone="warn" data-plan-warnings>
      <div v-for="(w, i) in warnings" :key="i" :data-plan-warning="w.code">
        {{ planWarningText(w, t, te, name) }}
      </div>
    </Notice>
  </div>
</template>

<style scoped>
.plan-notes {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  margin: 0.625rem 0 0;
}
.added {
  margin: 0;
  font-size: var(--fs-sm);
}
</style>
