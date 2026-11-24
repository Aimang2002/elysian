import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { Token, TokenCreateRequest } from '@/api/types'

export const useTokensStore = defineStore('tokens', () => {
  const items = ref<Token[]>([])
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref<unknown>(null)

  async function load(): Promise<void> {
    loading.value = true
    try {
      items.value = (await api.listTokens()).items
      loaded.value = true
      error.value = null
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  /** Creates a token and returns its secret; the store never keeps it. */
  async function create(req: TokenCreateRequest): Promise<string> {
    const t = await api.createToken(req)
    await load()
    return t.secret
  }

  async function revoke(id: string): Promise<void> {
    await api.revokeToken(id)
    await load()
  }

  return { items, loading, loaded, error, load, create, revoke }
})
