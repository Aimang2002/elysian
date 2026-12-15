<script setup lang="ts">
// The glass top bar (design guide section 4): logo with the node line from
// /nodes, then the clock, the automation light (SPEC-0007), the live pill,
// the theme switch and the account.
// On a phone it is 52px and keeps the logo, the pill and the switch; the
// clock and the account move into the tab bar's "more" sheet.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import { useClock } from '@/composables/useClock'
import { useMetaStore } from '@/stores/meta'
import { useUnitsStore } from '@/stores/units'
import { pad2 } from '@/utils/format'

import AccountMenu from './AccountMenu.vue'
import AutomationLight from './AutomationLight.vue'
import LivePill from './LivePill.vue'
import SealLogo from './SealLogo.vue'
import ThemeToggle from './ThemeToggle.vue'

const { t } = useI18n()
const word = 'ELYSIAN'
const meta = useMetaStore()
const units = useUnitsStore()
const clock = useClock()
const nodeLine = computed(() => {
  const n = meta.nodeLine
  return n ? `${n.name} · NODE ${pad2(n.index)}` : ''
})
</script>

<template>
  <header class="top" data-topbar>
    <RouterLink to="/" class="brand" :aria-label="t('app.name')">
      <SealLogo class="logo" :pulse="units.connection === 'live' ? 'live' : 'off'" />
      <span class="names">
        <span class="word">{{ word }}</span>
        <span v-if="nodeLine" class="node" data-node-line>{{ nodeLine }}</span>
      </span>
    </RouterLink>
    <div class="tools">
      <span class="clock" data-clock>{{ clock }}</span>
      <AutomationLight />
      <LivePill />
      <ThemeToggle />
      <span class="account"><AccountMenu /></span>
    </div>
  </header>
</template>

<style scoped>
.top {
  position: sticky;
  top: 0;
  z-index: 30;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  height: var(--topbar-h);
  padding: 0 var(--page-pad);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
  border-bottom: 1px solid var(--line);
}
@supports not (backdrop-filter: blur(1px)) {
  .top {
    background: var(--card);
  }
}
.brand {
  display: flex;
  align-items: center;
  gap: 0.875rem;
  min-width: 0;
  color: var(--text);
  text-decoration: none;
}
.brand:hover {
  text-decoration: none;
}
.names {
  display: flex;
  flex-direction: column;
  line-height: 1.15;
}
.word {
  font-family: var(--font-mono);
  font-size: var(--fs-sm);
  font-weight: 600;
  letter-spacing: 0.28em;
}
.node {
  font-family: var(--font-mono);
  font-size: 0.625rem;
  letter-spacing: 0.22em;
  color: var(--text-3);
  white-space: nowrap;
}
.tools {
  display: flex;
  align-items: center;
  gap: 0.625rem;
}
.clock {
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .top {
    gap: 0.625rem;
  }
  .brand {
    gap: 0.625rem;
  }
  .logo {
    width: 1.625rem;
    height: 1.625rem;
  }
  .word {
    font-size: var(--fs-xs);
    letter-spacing: 0.26em;
  }
  .node {
    font-size: 0.59375rem;
    letter-spacing: 0.2em;
  }
  .clock,
  .account {
    display: none;
  }
  .tools {
    gap: 0.5rem;
  }
}
</style>
