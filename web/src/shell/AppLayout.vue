<script setup lang="ts">
// The application shell (design guide section 6.1), from top to bottom: the
// glass top bar, then the side navigation next to the content column (max
// 1340px wide with the navigation), and on a phone the floating tab bar.
// The background layer is drawn once in App.vue, under all of it.
import { useI18n } from 'vue-i18n'
import { RouterView } from 'vue-router'

import { useUnitsStore } from '@/stores/units'

import PausedBanner from './PausedBanner.vue'
import SideNav from './SideNav.vue'
import TabBar from './TabBar.vue'
import TopBar from './TopBar.vue'

const { t } = useI18n()
const units = useUnitsStore()
</script>

<template>
  <div class="shell" data-shell>
    <TopBar />
    <div class="body">
      <SideNav />
      <main class="main">
        <div v-if="units.outage" class="outage" role="status" data-outage>{{ t('conn.staleBanner') }}</div>
        <PausedBanner />
        <RouterView />
      </main>
    </div>
    <TabBar />
  </div>
</template>

<style scoped>
.shell {
  position: relative;
  z-index: 1;
  min-height: 100vh;
}
.body {
  display: flex;
  align-items: flex-start;
  gap: var(--page-pad);
  max-width: var(--content-max);
  margin: 0 auto;
  padding: var(--page-pad);
}
.main {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  gap: var(--card-gap);
  min-width: 0;
}
.outage {
  padding: 0.625rem 1rem;
  border: 1px solid var(--warn-line);
  border-radius: var(--r-md);
  background: var(--warn-soft);
  color: var(--text);
  font-size: var(--fs-sm);
}
@media (max-width: 47.9375em) {
  .body {
    display: block;
    /* Room for the floating tab bar. */
    padding: 1.125rem var(--page-pad) 6.5rem;
  }
  .main {
    gap: 0.875rem;
  }
}
</style>
