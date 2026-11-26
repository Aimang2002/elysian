<script setup lang="ts">
// Night / day switch. Its icon shows the theme a click switches to: the sun
// at night, the moon by day.
import { MoonOutline, SunnyOutline } from '@vicons/ionicons5'
import { NIcon } from 'naive-ui'
import { useI18n } from 'vue-i18n'

import { useTheme } from '@/theme/useTheme'

const { t } = useI18n()
const { isDark, toggle } = useTheme()
</script>

<template>
  <button
    type="button"
    class="toggle"
    :aria-label="isDark ? t('theme.toDay') : t('theme.toNight')"
    :title="isDark ? t('theme.toDay') : t('theme.toNight')"
    data-theme-toggle
    @click="toggle"
  >
    <NIcon :component="isDark ? SunnyOutline : MoonOutline" :size="16" />
  </button>
</template>

<style scoped>
.toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 1px solid var(--line-2);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  cursor: pointer;
  transition:
    color var(--ease),
    background var(--ease);
}
.toggle:hover {
  color: var(--text);
  background: var(--hover);
}
@media (max-width: 767px) {
  .toggle {
    width: 36px;
    height: 36px;
  }
}
</style>
