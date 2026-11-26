<script setup lang="ts">
import { NBadge, NButton, NDropdown, NIcon, type DropdownOption } from 'naive-ui'
import {
  Checkmark,
  ContrastOutline,
  FileTrayFullOutline,
  GridOutline,
  ListOutline,
  MoonOutline,
  PersonCircleOutline,
  SettingsOutline,
  SunnyOutline,
  PowerOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import { computed, h } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'

import ConnectionIndicator from '@/components/ConnectionIndicator.vue'
import { useDiscoveryStore } from '@/stores/discovery'
import { usePreferencesStore, type ThemeChoice } from '@/stores/preferences'
import { useSessionStore } from '@/stores/session'
import { useUnitsStore } from '@/stores/units'

const { t } = useI18n()
const prefs = usePreferencesStore()
const session = useSessionStore()
const units = useUnitsStore()
const discovery = useDiscoveryStore()
const router = useRouter()
const route = useRoute()

// `routes` lists the route names belonging to each entry (a unit detail
// page belongs to "units"). Matching by name avoids the parent-route
// problem where "/" would count as active on every page.
const nav = [
  { name: 'overview', icon: GridOutline, routes: ['overview'] },
  { name: 'units', icon: ListOutline, routes: ['units', 'unit', 'unit-new', 'unit-edit'] },
  { name: 'inbox', icon: FileTrayFullOutline, routes: ['inbox'] },
  { name: 'jobs', icon: TimeOutline, routes: ['jobs', 'job'] },
  { name: 'boots', icon: PowerOutline, routes: ['boots', 'boot'] },
  { name: 'settings', icon: SettingsOutline, routes: ['settings'] },
] as const

const activeNav = computed(
  () => nav.find((n) => (n.routes as readonly string[]).includes(String(route.name ?? '')))?.name ?? null,
)

const themeIcons: Record<ThemeChoice, typeof SunnyOutline> = {
  system: ContrastOutline,
  light: SunnyOutline,
  dark: MoonOutline,
}
const themeOptions = computed<DropdownOption[]>(() =>
  (['system', 'light', 'dark'] as const).map((key) => ({
    key,
    label: t(`theme.${key}`),
    icon: () => h(NIcon, { component: prefs.theme === key ? Checkmark : themeIcons[key] }),
  })),
)
const userOptions = computed(() => [{ key: 'logout', label: t('auth.logout') }])

function onTheme(key: ThemeChoice): void {
  prefs.theme = key
}

async function onUser(key: string): Promise<void> {
  if (key === 'logout') {
    units.reset()
    await session.logout()
    await router.push({ name: 'login' })
  }
}
</script>

<template>
  <div class="shell">
    <header class="top">
      <RouterLink to="/" class="brand">{{ t('app.name') }}</RouterLink>
      <nav class="nav">
        <RouterLink
          v-for="n in nav"
          :key="n.name"
          :to="{ name: n.name }"
          class="nav-item"
          :class="{ active: activeNav === n.name }"
          active-class=""
          exact-active-class=""
          :aria-current="activeNav === n.name ? 'page' : undefined"
          :data-nav="n.name"
        >
          <NIcon :component="n.icon" :size="18" aria-hidden="true" />
          <span class="nav-label">{{ t(`nav.${n.name}`) }}</span>
          <NBadge
            v-if="n.name === 'inbox' && discovery.count > 0"
            :value="discovery.count"
            :max="99"
            type="info"
            class="nav-badge"
            data-nav-badge
          />
        </RouterLink>
      </nav>
      <div class="tools">
        <ConnectionIndicator />
        <NDropdown :options="themeOptions" trigger="click" @select="onTheme">
          <NButton
            quaternary
            circle
            size="small"
            :title="t('theme.toggle', { mode: t(`theme.${prefs.theme}`) })"
            data-theme-toggle
          >
            <template #icon><NIcon :component="themeIcons[prefs.theme]" /></template>
          </NButton>
        </NDropdown>
        <NDropdown :options="userOptions" trigger="click" @select="onUser">
          <NButton
            quaternary
            circle
            size="small"
            :title="t('auth.signedInAs', { name: session.me?.principal.name ?? '' })"
          >
            <template #icon><NIcon :component="PersonCircleOutline" /></template>
          </NButton>
        </NDropdown>
      </div>
    </header>
    <main>
      <RouterView />
    </main>
  </div>
</template>

<style scoped>
.top {
  position: sticky;
  top: 0;
  z-index: 10;
  height: var(--ops-header-h);
  box-sizing: border-box;
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 8px 16px;
  background: var(--ops-surface);
  border-bottom: 1px solid var(--ops-border);
}
.brand {
  font-weight: 700;
  color: inherit;
  text-decoration: none;
}
.nav {
  display: flex;
  gap: 4px;
  flex: 1;
}
.nav-badge {
  margin-left: 2px;
}
.nav-item {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 6px 10px;
  border-radius: 6px;
  color: var(--ops-muted);
  text-decoration: none;
  font-size: 14px;
}
.nav-item.active {
  color: var(--ops-text);
  background: var(--ops-bg);
  font-weight: 600;
}
.tools {
  display: flex;
  align-items: center;
  gap: 6px;
}
@media (max-width: 640px) {
  .top {
    gap: 8px;
    padding: 6px 10px;
  }
  .brand {
    display: none;
  }
  .nav-label {
    display: none;
  }
  .nav-item {
    padding: 8px;
  }
}
</style>
