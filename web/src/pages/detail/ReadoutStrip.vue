<script setup lang="ts">
// The five readouts under the page head (design guide 6.4): state, uptime,
// PID or container ID, restarts, start on boot. Each has a monospace code,
// a value and a muted line. The boot cell carries the start-on-boot switch.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import BootToggle from '@/components/BootToggle.vue'
import { present } from '@/status/present'
import Card from '@/ui/Card.vue'
import Eyebrow from '@/ui/Eyebrow.vue'
import { formatPoint, formatSpan } from '@/utils/format'
import { bootSettingLabel } from '@/utils/messages'

const props = defineProps<{ unit: UnitView; now: number }>()
const { t, te } = useI18n()

// The monospace codes are labels of the design, not text to translate.
const codes = { state: 'STATE', uptime: 'UPTIME', restarts: 'RESTARTS', boot: 'BOOT' }
const p = computed(() => present(props.unit))
const s = computed(() => props.unit.status)
const started = computed(() => {
  const at = s.value.started_at ? Date.parse(s.value.started_at) : NaN
  return Number.isNaN(at) || at < 946684800000 ? null : at
})
const running = computed(() => s.value.phase === 'running' && started.value !== null)

// A process has a PID, a container a short ID; the cell shows whichever the
// provider reports.
const id = computed(() => {
  if (s.value.pid) return { code: 'PID', value: String(s.value.pid), sub: t('detail.sub.pid') }
  const cid = s.value.attributes?.container_id
  if (cid) return { code: 'ID', value: cid.slice(0, 12), sub: t('detail.sub.containerId') }
  return { code: 'PID', value: '—', sub: t('detail.sub.pid') }
})
const health = computed(() =>
  s.value.health === 'disabled' ? t('detail.sub.noHealth') : t(`health.${s.value.health}`),
)
const setting = computed(() => s.value.boot_setting)
const enabled = computed(() => props.unit.unit.spec.enabled === true)
</script>

<template>
  <Card :aria-label="t('detail.readouts')" class="strip" data-readouts>
    <div class="cells">
      <div class="cell" data-cell="state">
        <Eyebrow tone="muted" small>{{ codes.state }}</Eyebrow>
        <span class="value" :class="`tone-${p.tone}`">{{ t(p.label) }}</span>
        <span class="sub">{{ health }}</span>
      </div>
      <div class="cell" data-cell="uptime">
        <Eyebrow tone="muted" small>{{ codes.uptime }}</Eyebrow>
        <span class="value">{{ running ? formatSpan((now - started!) / 1000, t) : '—' }}</span>
        <span class="sub">{{
          started
            ? t('detail.sub.since', { time: formatPoint(s.started_at, t, now) })
            : t('detail.sub.notRunning')
        }}</span>
      </div>
      <div class="cell" data-cell="id">
        <Eyebrow tone="muted" small>{{ id.code }}</Eyebrow>
        <span class="value mono">{{ id.value }}</span>
        <span class="sub">{{ id.sub }}</span>
      </div>
      <div class="cell" data-cell="restarts">
        <Eyebrow tone="muted" small>{{ codes.restarts }}</Eyebrow>
        <span class="value mono">{{ s.restarts }}</span>
        <span class="sub">{{ t('detail.sub.restarts') }}</span>
      </div>
      <div class="cell" data-cell="boot">
        <Eyebrow tone="muted" small>{{ codes.boot }}</Eyebrow>
        <span class="value boot"
          ><BootToggle :unit="unit" /><span>{{
            enabled ? t('detail.sub.bootOn') : t('detail.sub.bootOff')
          }}</span></span
        >
        <span class="sub">{{
          setting
            ? t('detail.sub.bootSetting', {
                kind: bootSettingLabel(setting.kind, t, te),
                value: setting.value,
              })
            : ' '
        }}</span>
      </div>
    </div>
  </Card>
</template>

<style scoped>
/* The layout follows the card's own width, not the window's: five equal
   columns from 600px, otherwise two columns with the boot cell across. */
.strip {
  container-type: inline-size;
  container-name: strip;
}
.cells {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.cell {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
  padding: 0.75rem 1rem;
  border-right: 1px solid var(--line);
  border-bottom: 1px solid var(--line);
}
.cell:nth-child(2n) {
  border-right: 0;
}
.cell:last-child {
  grid-column: 1 / -1;
  border-bottom: 0;
  border-right: 0;
}
@container strip (min-width: 37.5rem) {
  .cells {
    grid-template-columns: repeat(5, minmax(0, 1fr));
  }
  .cell {
    padding: 0.875rem 1rem;
    border-bottom: 0;
    border-right: 1px solid var(--line);
  }
  .cell:nth-child(2n) {
    border-right: 1px solid var(--line);
  }
  .cell:last-child {
    grid-column: auto;
    border-right: 0;
  }
}
.value {
  font-size: 1.125rem;
  font-weight: 600;
  line-height: 1.3;
}
.value.mono {
  font-size: 1rem;
}
.boot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem 0.625rem;
  font-size: 1rem;
  white-space: nowrap;
}
.sub {
  min-height: 1.125rem;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.tone-warn {
  color: var(--warn);
}
.tone-danger {
  color: var(--danger);
}
.tone-busy {
  color: var(--busy);
}
.tone-muted,
.tone-unknown {
  color: var(--text-2);
}
</style>
