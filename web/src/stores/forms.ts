import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { api } from '@/api/client'
import type { JsonSchema } from '@/api/types'

import { useMetaStore } from './meta'

/** Schemas and templates that drive the create/edit form. */
export const useFormsStore = defineStore('forms', () => {
  const unitSchema = ref<JsonSchema | null>(null)
  const meta = useMetaStore()
  /** The providers; the meta store owns them (the overview needs their display too). */
  const providers = computed(() => meta.providers)
  const loading = ref(false)
  const error = ref<unknown>(null)

  async function load(force = false): Promise<void> {
    if (unitSchema.value && !force) return
    loading.value = true
    try {
      const [s] = await Promise.all([api.unitSchema(), meta.load(force)])
      if (meta.error) throw meta.error
      unitSchema.value = s.schema
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  const provider = meta.provider

  return { unitSchema, providers, loading, error, load, provider }
})
