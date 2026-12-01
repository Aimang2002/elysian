import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { Runbook } from '@/api/types'

/** Alert runbooks (SPEC-0007 3.6): the settings section's list and toggles. */
export const useRunbooksStore = defineStore('runbooks', () => {
  const items = ref<Runbook[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)
  const busy = ref<string | null>(null)

  async function load(): Promise<void> {
    loading.value = true
    try {
      items.value = (await api.listRunbooks()).items
      error.value = null
      loaded.value = true
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  async function setEnabled(name: string, enabled: boolean): Promise<void> {
    busy.value = name
    try {
      const v = await api.putRunbook(name, enabled)
      items.value = items.value.map((b) => (b.name === name ? v : b))
    } finally {
      busy.value = null
    }
  }

  return { items, loaded, loading, error, busy, load, setEnabled }
})
