<script setup lang="ts">
// The application shell (design guide section 6.1), from top to bottom: the
// glass top bar, then the side navigation next to the content column (max
// 1340px wide with the navigation), and on a phone the floating tab bar.
// The background layer is drawn once in App.vue, under all of it. The build
// version sits in the bottom-right corner on every page (not on a phone, where
// the tab bar is; the overview sign-off carries it there).
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterView, useRoute } from 'vue-router'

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

// Entering a page (a new path, not a new query: paging and filters keep the
// path) lets its first cards rise in turn (SPEC-0021). The mark alternates
// so a quick second visit plays again, and goes after the entrance window,
// so a card that appears later (a page of a list, a filter) just appears.
const route = useRoute()
const enter = ref<'a' | 'b' | ''>('')
let clearEnter: ReturnType<typeof setTimeout> | null = null
watch(
  () => route.path,
  () => {
    enter.value = enter.value === 'a' ? 'b' : 'a'
    if (clearEnter) clearTimeout(clearEnter)
    clearEnter = setTimeout(() => (enter.value = ''), 1200)
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  if (clearEnter) clearTimeout(clearEnter)
})
</script>

<template>
  <div class="shell" data-shell>
    <TopBar />
    <div class="body">
      <SideNav />
      <main class="main" :data-enter="enter || undefined">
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
/* Entering a page (SPEC-0021): its first six cards
   rise in turn. Two identical animations so a new entrance restarts it. */
.main[data-enter='a'] :deep(.card) {
  animation: card-rise-a 0.28s ease-out both;
}
.main[data-enter='b'] :deep(.card) {
  animation: card-rise-b 0.28s ease-out both;
}
.main[data-enter] :deep(.card):nth-child(2) {
  animation-delay: 60ms;
}
.main[data-enter] :deep(.card):nth-child(3) {
  animation-delay: 120ms;
}
.main[data-enter] :deep(.card):nth-child(4) {
  animation-delay: 180ms;
}
.main[data-enter] :deep(.card):nth-child(5) {
  animation-delay: 240ms;
}
.main[data-enter] :deep(.card):nth-child(n + 6) {
  animation-delay: 300ms;
}
@keyframes card-rise-a {
  from {
    opacity: 0;
    transform: translateY(0.5rem);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@keyframes card-rise-b {
  from {
    opacity: 0;
    transform: translateY(0.5rem);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .main[data-enter] :deep(.card) {
    animation: none;
  }
}
</style>
