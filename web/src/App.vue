<script setup lang="ts">
import {
  NConfigProvider,
  NDialogProvider,
  NGlobalStyle,
  NMessageProvider,
  darkTheme,
  dateZhCN,
  zhCN,
  useOsTheme,
  type GlobalThemeOverrides,
} from 'naive-ui'
import { computed, watchEffect } from 'vue'
import { RouterView } from 'vue-router'

import AppHooks from '@/AppHooks.vue'
import ConfirmHost from '@/components/ConfirmHost.vue'
import { usePreferencesStore } from '@/stores/preferences'

const prefs = usePreferencesStore()
const os = useOsTheme()
const dark = computed(() => (prefs.theme === 'system' ? os.value === 'dark' : prefs.theme === 'dark'))

watchEffect(() => {
  document.documentElement.classList.toggle('dark', dark.value)
})

// A calm palette: one muted accent, no loud primary blue.
const overrides: GlobalThemeOverrides = {
  common: {
    primaryColor: '#2f6f5e',
    primaryColorHover: '#3a836f',
    primaryColorPressed: '#265b4d',
    primaryColorSuppl: '#3a836f',
    borderRadius: '6px',
  },
}
</script>

<template>
  <NConfigProvider
    :theme="dark ? darkTheme : null"
    :theme-overrides="overrides"
    :locale="zhCN"
    :date-locale="dateZhCN"
  >
    <NGlobalStyle />
    <NMessageProvider>
      <NDialogProvider>
        <AppHooks />
        <ConfirmHost />
        <RouterView />
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>
