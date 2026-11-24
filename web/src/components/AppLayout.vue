<script setup lang="ts">
import { NButton, NDropdown, NIcon } from 'naive-ui'
import {
  ContrastOutline,
  GridOutline,
  ListOutline,
  MoonOutline,
  PersonCircleOutline,
  SettingsOutline,
  SunnyOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, RouterView, useRouter } from 'vue-router'

import ConnectionIndicator from '@/components/ConnectionIndicator.vue'
import { usePreferencesStore } from '@/stores/preferences'
import { useSessionStore } from '@/stores/session'
import { useUnitsStore } from '@/stores/units'

const { t } = useI18n()
const prefs = usePreferencesStore()
const session = useSessionStore()
const units = useUnitsStore()
const router = useRouter()

const nav = [
  { name: 'overview', icon: GridOutline },
  { name: 'units', icon: ListOutline },
  { name: 'jobs', icon: TimeOutline },
  { name: 'settings', icon: SettingsOutline },
] as const

const themeIcon = computed(() =>
  prefs.theme === 'light' ? SunnyOutline : prefs.theme === 'dark' ? MoonOutline : ContrastOutline,
)
const userOptions = computed(() => [{ key: 'logout', label: t('auth.logout') }])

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
          active-class="active"
        >
          <NIcon :component="n.icon" :size="18" aria-hidden="true" />
          <span class="nav-label">{{ t(`nav.${n.name}`) }}</span>
        </RouterLink>
      </nav>
      <div class="tools">
        <ConnectionIndicator />
        <NButton
          quaternary
          circle
          size="small"
          :title="t('theme.toggle', { mode: t(`theme.${prefs.theme}`) })"
          @click="prefs.cycleTheme()"
        >
          <template #icon><NIcon :component="themeIcon" /></template>
        </NButton>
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
