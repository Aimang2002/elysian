import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { api } from '@/api/client'
import type { Automation } from '@/api/types'

import { useSessionStore } from './session'
import { useUnitsStore } from './units'

/**
 * The global automation switch (SPEC-0007 3.1): the top bar's light and
 * the site-wide banner. automation.changed events reload it.
 */
export const useAutomationStore = defineStore('automation', () => {
  const state = ref<Automation | null>(null)
  const busy = ref(false)
  let unsubscribe: (() => void) | null = null

  const paused = computed(() => state.value?.paused === true)
  /** Only a person can resume (automation:resume is in the forbidden zone). */
  const canResume = computed(() => useSessionStore().me?.principal.kind === 'user')

  async function load(): Promise<void> {
    try {
      state.value = await api.getAutomation()
    } catch {
      state.value = null
    }
  }

  async function pause(reason?: string): Promise<void> {
    busy.value = true
    try {
      state.value = await api.pauseAutomation(reason)
    } finally {
      busy.value = false
    }
  }

  async function resume(): Promise<void> {
    busy.value = true
    try {
      state.value = await api.resumeAutomation()
    } finally {
      busy.value = false
    }
  }

  function watchLive(): void {
    if (unsubscribe) return
    unsubscribe = useUnitsStore().onEvent((ev) => {
      if (ev.type === 'automation.changed') void load()
    })
  }

  function unwatch(): void {
    unsubscribe?.()
    unsubscribe = null
    state.value = null
  }

  return { state, busy, paused, canResume, load, pause, resume, watchLive, unwatch }
})
