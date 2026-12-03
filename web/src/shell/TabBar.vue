<script setup lang="ts">
// The floating bottom tab bar of the phone layout (design guide section 2.5
// and 6.2): 总览 / 服务 / 任务 / 更多. "More" opens the sheet with the
// remaining pages and the account.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'

import { useAlertsStore } from '@/stores/alerts'
import { useApprovalsStore } from '@/stores/approvals'
import { useDiscoveryStore } from '@/stores/discovery'
import { useUnitsStore } from '@/stores/units'

import MoreSheet from './MoreSheet.vue'
import { moreNames, navItems, navOf, tabNames, type NavName } from './nav'

const { t } = useI18n()
const route = useRoute()
const units = useUnitsStore()
const discovery = useDiscoveryStore()
const alerts = useAlertsStore()
const approvals = useApprovalsStore()

const active = computed(() => navOf(route.name))
const moreActive = computed(() => (active.value ? moreNames.includes(active.value) : false))
const tabs = computed(() => navItems.filter((n) => tabNames.includes(n.name)))
const showMore = ref(false)

const badge = (name: NavName): number => (name === 'overview' ? units.counts.attention : 0)
/** The "more" tab carries the alert, approval and inbox counts, so they are not lost behind the sheet. */
const moreBadge = computed(() => alerts.counts.unacknowledged + approvals.pending + discovery.count)
</script>

<template>
  <nav class="tabs" :aria-label="t('nav.label')" data-tabbar>
    <RouterLink
      v-for="n in tabs"
      :key="n.name"
      :to="{ name: n.name }"
      class="tab"
      :class="{ active: active === n.name }"
      active-class=""
      exact-active-class=""
      :aria-current="active === n.name ? 'page' : undefined"
      :data-tab="n.name"
    >
      <span class="code">{{ n.code }}</span>
      <span class="label">{{ t(`nav.${n.name}`) }}</span>
      <span v-if="badge(n.name) > 0" class="badge">{{ badge(n.name) }}</span>
    </RouterLink>
    <button
      type="button"
      class="tab"
      :class="{ active: moreActive }"
      aria-haspopup="dialog"
      :aria-expanded="showMore"
      data-tab="more"
      @click="showMore = true"
    >
      <span class="code">··</span>
      <span class="label">{{ t('nav.more') }}</span>
      <span v-if="moreBadge > 0" class="badge">{{ moreBadge }}</span>
    </button>
  </nav>
  <MoreSheet v-model:show="showMore" />
</template>

<style scoped>
.tabs {
  position: fixed;
  z-index: 40;
  left: 0.75rem;
  right: 0.75rem;
  bottom: calc(1rem + env(safe-area-inset-bottom, 0px));
  display: none;
  grid-template-columns: repeat(4, 1fr);
  height: 3.875rem;
  padding: 0.375rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
}
@supports not (backdrop-filter: blur(1px)) {
  .tabs {
    background: var(--card);
  }
}
@media (max-width: 47.9375em) {
  .tabs {
    display: grid;
  }
}
.tab {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  min-height: 2.75rem;
  padding: 0;
  border: 0;
  border-radius: var(--r-md);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  text-decoration: none;
  cursor: pointer;
  transition: background var(--ease);
}
.tab:hover {
  text-decoration: none;
}
.tab.active {
  background: var(--accent-soft);
  color: var(--text);
}
.code {
  font-family: var(--font-mono);
  font-size: 0.625rem;
  letter-spacing: 0.06em;
  color: var(--text-3);
}
.tab.active .code {
  color: var(--accent);
}
.label {
  font-size: var(--fs-xs);
}
.badge {
  position: absolute;
  top: 0.25rem;
  right: 0.875rem;
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 1rem;
  height: 1rem;
  padding: 0 0.25rem;
  border-radius: var(--r-pill);
  background: var(--warn);
  color: var(--on-warn);
  font-size: var(--fs-eyebrow);
  font-weight: 600;
  line-height: 1;
}
</style>
