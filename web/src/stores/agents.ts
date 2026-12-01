import { defineStore } from 'pinia'
import { ref } from 'vue'

import { api } from '@/api/client'
import type { Agent, AgentCreated, AgentList, AgentRequest } from '@/api/types'

/** AI agents (SPEC-0007 3.3): the settings section's list and actions. */
export const useAgentsStore = defineStore('agents', () => {
  const items = ref<Agent[]>([])
  const templates = ref<AgentList['templates']>([])
  const loaded = ref(false)
  const loading = ref(false)
  const error = ref<unknown>(null)

  async function load(): Promise<void> {
    loading.value = true
    try {
      const list = await api.listAgents()
      items.value = list.items
      templates.value = list.templates
      error.value = null
      loaded.value = true
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  async function create(body: AgentRequest): Promise<AgentCreated> {
    const a = await api.createAgent(body)
    await load()
    return a
  }

  async function rotate(name: string): Promise<AgentCreated> {
    const a = await api.rotateAgentCredential(name)
    await load()
    return a
  }

  async function revoke(name: string): Promise<void> {
    await api.revokeAgentCredential(name)
    await load()
  }

  async function remove(name: string): Promise<void> {
    await api.deleteAgent(name)
    await load()
  }

  return { items, templates, loaded, loading, error, load, create, rotate, revoke, remove }
})
