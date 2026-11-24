import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { Me } from '@/api/types'

export const useSessionStore = defineStore('session', () => {
  const me = ref<Me | null>(null)
  const checked = ref(false)

  const loggedIn = computed(() => me.value !== null)
  const csrf = computed(() => me.value?.csrf_token ?? null)

  /** Loads the current principal once; false when not logged in. */
  async function ensure(): Promise<boolean> {
    if (checked.value) return loggedIn.value
    try {
      me.value = await api.me()
    } catch (e) {
      if (!(e instanceof ApiError && e.code === 'unauthenticated')) throw e
      me.value = null
    } finally {
      checked.value = true
    }
    return loggedIn.value
  }

  async function login(username: string, password: string): Promise<void> {
    me.value = await api.login(username, password)
    checked.value = true
  }

  async function logout(): Promise<void> {
    try {
      await api.logout()
    } finally {
      clear()
    }
  }

  function clear(): void {
    me.value = null
    checked.value = true
  }

  return { me, checked, loggedIn, csrf, ensure, login, logout, clear }
})
