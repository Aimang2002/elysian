<script setup lang="ts">
import { NConfigProvider, NDialogProvider, NMessageProvider, darkTheme, dateZhCN, zhCN } from 'naive-ui'
import { computed } from 'vue'
import { RouterView } from 'vue-router'

import AppHooks from '@/AppHooks.vue'
import ConfirmHost from '@/components/ConfirmHost.vue'
import Atmosphere from '@/shell/Atmosphere.vue'
import { themeOverrides } from '@/styles/theme'
import { useTheme } from '@/theme/useTheme'

const { mode, isDark } = useTheme()
const overrides = computed(() => themeOverrides(mode.value))
</script>

<template>
  <Atmosphere />
  <NConfigProvider
    abstract
    :theme="isDark ? darkTheme : null"
    :theme-overrides="overrides"
    :locale="zhCN"
    :date-locale="dateZhCN"
  >
    <NMessageProvider>
      <NDialogProvider>
        <AppHooks />
        <ConfirmHost />
        <RouterView />
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>
