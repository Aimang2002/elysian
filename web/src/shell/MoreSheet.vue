<script setup lang="ts">
// The "more" sheet of the phone layout: the pages that do not fit in the
// tab bar (未纳管, 开机记录, 设置) and the account.
import { NDrawer } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'

import { useAlertsStore } from '@/stores/alerts'
import { useApprovalsStore } from '@/stores/approvals'
import { useDiscoveryStore } from '@/stores/discovery'
import { useSessionStore } from '@/stores/session'
import { useUnitsStore } from '@/stores/units'

import { moreNames, navItems, navOf } from './nav'

const show = defineModel<boolean>('show', { required: true })
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const discovery = useDiscoveryStore()
const alerts = useAlertsStore()
const approvals = useApprovalsStore()
const badge = (name: string): number =>
  name === 'inbox'
    ? discovery.count
    : name === 'alerts'
      ? alerts.counts.unacknowledged
      : name === 'approvals'
        ? approvals.pending
        : 0
const session = useSessionStore()
const units = useUnitsStore()

const items = computed(() => navItems.filter((n) => moreNames.includes(n.name)))
const active = computed(() => navOf(route.name))
const name = computed(() => session.me?.principal.name ?? '')

async function logout(): Promise<void> {
  show.value = false
  units.reset()
  await session.logout()
  await router.push({ name: 'login' })
}
</script>

<template>
  <NDrawer v-model:show="show" placement="bottom" height="auto" :auto-focus="false" :trap-focus="true">
    <div class="sheet" role="dialog" :aria-label="t('nav.more')" data-more-sheet>
      <span class="grab" aria-hidden="true" />
      <RouterLink
        v-for="n in items"
        :key="n.name"
        :to="{ name: n.name }"
        class="row"
        :class="{ active: active === n.name }"
        :aria-current="active === n.name ? 'page' : undefined"
        :data-more="n.name"
        @click="show = false"
      >
        <span class="code">{{ n.code }}</span>
        <span class="label">{{ t(`nav.${n.name}`) }}</span>
        <span v-if="badge(n.name) > 0" class="badge">{{ badge(n.name) }}</span>
      </RouterLink>
      <div class="account" data-more-account>
        <span class="who"
          ><span class="code">··</span><span class="label">{{ t('nav.account') }}</span
          ><span class="name mono">{{ name }}</span></span
        >
        <button type="button" class="logout" data-logout @click="logout">{{ t('auth.logout') }}</button>
      </div>
    </div>
  </NDrawer>
</template>

<style scoped>
.sheet {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 0.625rem 0.75rem calc(1rem + env(safe-area-inset-bottom, 0px));
  border-top: 1px solid var(--line-2);
  border-radius: var(--r-lg) var(--r-lg) 0 0;
  background: var(--pop);
  color: var(--text);
}
.grab {
  align-self: center;
  width: 2.25rem;
  height: 0.25rem;
  margin-bottom: 0.5rem;
  border-radius: var(--r-pill);
  background: var(--line-strong);
}
.row,
.account {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  min-height: 3.25rem;
  padding: 0 0.75rem;
  border-radius: var(--r-md);
  color: var(--text-2);
  text-decoration: none;
}
.row:hover {
  text-decoration: none;
}
.row.active {
  background: var(--accent-soft);
  color: var(--text);
}
.row .label {
  flex-grow: 1;
}
.code {
  min-width: 1.6875rem;
  font-family: var(--font-mono);
  font-size: var(--fs-eyebrow);
  letter-spacing: 0.06em;
  color: var(--text-3);
}
.row.active .code {
  color: var(--accent);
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
.account {
  margin-top: 0.375rem;
  border-top: 1px solid var(--line);
  border-radius: 0;
}
.who {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  min-width: 0;
}
.name {
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text);
  font-size: var(--fs-sm);
}
.logout {
  height: 2.75rem;
  padding: 0 1rem;
  border: 1px solid var(--line-strong);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text);
  font: inherit;
  font-weight: 500;
  cursor: pointer;
}
</style>
