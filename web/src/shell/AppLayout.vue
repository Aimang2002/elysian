<script setup lang="ts">
// The application shell (design guide section 6.1), from top to bottom: the
// glass top bar, then the side navigation next to the content column (max
// 1340px wide with the navigation), and on a phone the floating tab bar.
// The background layer is drawn once in App.vue, under all of it. The build
// version sits in the bottom-right corner on every page (not on a phone, where
// the tab bar is; the overview sign-off carries it there).
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterView } from 'vue-router'

import { useMetaStore } from '@/stores/meta'
import { useUnitsStore } from '@/stores/units'

import PausedBanner from './PausedBanner.vue'
import SideNav from './SideNav.vue'
import TabBar from './TabBar.vue'
import TopBar from './TopBar.vue'

const { t } = useI18n()
const units = useUnitsStore()
const meta = useMetaStore()
const version = computed(() => ['ELYSIAN', meta.versionLabel].filter(Boolean).join(' · '))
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
    <span class="version" data-version
      ><span class="egg" data-version-egg>{{ t('shell.egg') }}</span
      ><span>{{ version }}</span></span
    >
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
.version {
  position: fixed;
  right: 1rem;
  bottom: 0.75rem;
  z-index: 20;
  font-family: var(--font-mono);
  font-size: var(--fs-mono-xs);
  letter-spacing: 0.2em;
  color: var(--text-3);
  white-space: nowrap;
  /* A small glass chip, so rows scrolling underneath never collide with the text. */
  padding: 0.3rem 0.65rem;
  border: 1px solid var(--line);
  border-radius: var(--r-pill);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
}
@supports not (backdrop-filter: blur(1px)) {
  .version {
    background: var(--card);
  }
}
/* A line that shows only while the pointer rests on the version. */
.egg {
  display: inline-block;
  max-width: 0;
  overflow: hidden;
  vertical-align: bottom;
  opacity: 0;
  transition:
    max-width 0.4s ease,
    margin 0.4s ease,
    opacity 0.4s ease;
}
.version:hover .egg {
  max-width: 14em;
  margin-right: 1em;
  opacity: 1;
}
@media (prefers-reduced-motion: reduce) {
  .egg {
    transition: none;
  }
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
  .version {
    display: none;
  }
}
</style>
