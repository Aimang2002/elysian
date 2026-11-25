import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { JsonSchema, ProviderInfo } from '@/api/types'

/** Schemas and templates that drive the create/edit form. */
export const useFormsStore = defineStore('forms', () => {
  const unitSchema = ref<JsonSchema | null>(null)
  const providers = ref<ProviderInfo[]>([])
  const loading = ref(false)
  const error = ref<unknown>(null)

  async function load(force = false): Promise<void> {
    if (unitSchema.value && !force) return
    loading.value = true
    try {
      const [s, p] = await Promise.all([api.unitSchema(), api.providers()])
      unitSchema.value = s.schema
      providers.value = p.items
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  function provider(kind: string | undefined): ProviderInfo | undefined {
    return providers.value.find((p) => p.kind === kind)
  }

  return { unitSchema, providers, loading, error, load, provider }
})
