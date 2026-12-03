<script setup lang="ts">
// The numbered glass side navigation (design guide section 4). At 768-1199px
// it collapses to the two-digit codes; the name then shows as a tooltip on
// hover and focus and the badge becomes a dot. Below 768px the tab bar
// replaces it.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'

import { useAlertsStore } from '@/stores/alerts'
import { useApprovalsStore } from '@/stores/approvals'
import { useDiscoveryStore } from '@/stores/discovery'
import { useMetaStore } from '@/stores/meta'
import { useUnitsStore } from '@/stores/units'

import { navGroups, navOf, type NavName } from './nav'

const { t } = useI18n()
const route = useRoute()
const discovery = useDiscoveryStore()
const alerts = useAlertsStore()
const approvals = useApprovalsStore()
const units = useUnitsStore()
const meta = useMetaStore()

const active = computed(() => navOf(route.name))
const foot = computed(() => ['OPERATIONS', meta.versionLabel].filter(Boolean).join(' · '))

/** Badge counts: what needs attention on the overview, what is unmanaged in the inbox. */
const badges = computed<Partial<Record<NavName, number>>>(() => ({
  overview: units.counts.attention,
  inbox: discovery.count,
  alerts: alerts.counts.unacknowledged,
  approvals: approvals.pending,
}))
</script>

<template>
  <nav class="side" :aria-label="t('nav.label')" data-sidenav>
    <template v-for="g in navGroups" :key="g.group">
      <span class="group">{{ t(`nav.group.${g.group}`) }}</span>
      <RouterLink
        v-for="n in g.items"
        :key="n.name"
        :to="{ name: n.name }"
        class="item"
        :class="{ active: active === n.name }"
        active-class=""
        exact-active-class=""
        :aria-current="active === n.name ? 'page' : undefined"
        :data-nav="n.name"
      >
        <span class="code">{{ n.code }}</span>
        <span class="label">{{ t(`nav.${n.name}`) }}</span>
        <span v-if="(badges[n.name] ?? 0) > 0" class="badge" data-nav-badge>{{ badges[n.name] }}</span>
      </RouterLink>
    </template>
    <span class="foot">{{ foot }}</span>
  </nav>
</template>

<style scoped>
.side {
  position: sticky;
  top: calc(var(--topbar-h) + var(--page-pad));
  align-self: flex-start;
  display: flex;
  flex: none;
  flex-direction: column;
  gap: 0.25rem;
  width: var(--sidebar-w);
  padding: 0.75rem;
  border: 1px solid var(--line);
  border-radius: var(--r-lg);
  background: var(--glass);
  backdrop-filter: blur(14px);
}
@supports not (backdrop-filter: blur(1px)) {
  .side {
    background: var(--card);
  }
}
.group {
  padding: 0.625rem 0.75rem 0.25rem;
  font-size: var(--fs-xs);
  font-weight: 500;
  color: var(--text-3);
}
.item {
  position: relative;
  display: flex;
  align-items: center;
  gap: 0.5rem;
  min-height: 2.25rem;
  padding: 0 0.75rem;
  border-radius: var(--r-sm);
  color: var(--text-2);
  text-decoration: none;
  transition:
    background var(--ease),
    color var(--ease);
}
.item:hover {
  background: var(--hover);
  text-decoration: none;
}
.item.active {
  background: var(--accent-soft);
  color: var(--text);
}
.code {
  min-width: 1.6875rem;
  font-family: var(--font-mono);
  font-size: var(--fs-eyebrow);
  letter-spacing: 0.06em;
  color: var(--text-3);
}
.item.active .code {
  color: var(--accent);
}
.label {
  flex-grow: 1;
}
.badge {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 1.125rem;
  height: 1.125rem;
  padding: 0 0.3125rem;
  border-radius: var(--r-pill);
  background: var(--warn);
  color: var(--on-warn);
  font-size: var(--fs-xs);
  font-weight: 600;
  line-height: 1;
}
.foot {
  margin-top: 1.25rem;
  padding: 0.75rem 0.75rem 0.25rem;
  border-top: 1px solid var(--line);
  font-family: var(--font-mono);
  font-size: var(--fs-mono-xs);
  letter-spacing: 0.2em;
  color: var(--text-3);
  white-space: nowrap;
}

/* 768-1199px: codes only, names as tooltips, badges as dots. */
@media (min-width: 48em) and (max-width: 74.9375em) {
  .side {
    width: 4rem;
    padding: 0.75rem 0.5rem;
    align-items: stretch;
  }
  .group {
    height: 1px;
    margin: 0.5rem 0.5rem 0.25rem;
    padding: 0;
    overflow: hidden;
    font-size: 0;
    background: var(--line);
  }
  .group:first-child {
    display: none;
  }
  .item {
    justify-content: center;
    padding: 0;
  }
  .code {
    min-width: 0;
  }
  .label {
    position: absolute;
    left: calc(100% + 0.625rem);
    top: 50%;
    z-index: 5;
    padding: 0.375rem 0.625rem;
    transform: translateY(-50%);
    border: 1px solid var(--line-2);
    border-radius: var(--r-sm);
    background: var(--pop);
    box-shadow: var(--shadow-pop);
    color: var(--text);
    font-size: var(--fs-sm);
    white-space: nowrap;
    pointer-events: none;
    opacity: 0;
    visibility: hidden;
    transition: opacity var(--ease);
  }
  .item:hover .label,
  .item:focus-visible .label {
    opacity: 1;
    visibility: visible;
  }
  .badge {
    position: absolute;
    top: 0.375rem;
    right: 0.5rem;
    min-width: 0;
    width: 0.5rem;
    height: 0.5rem;
    padding: 0;
    overflow: hidden;
    font-size: 0;
  }
  .foot {
    display: none;
  }
}
@media (max-width: 47.9375em) {
  .side {
    display: none;
  }
}
</style>
