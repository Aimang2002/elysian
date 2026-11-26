import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { api } from '@/api/client'
import type { Node, ProviderInfo } from '@/api/types'

/** The shape of a board header: what a provider declares about itself (`display`). */
export interface BoardDisplay {
  kind: string
  code: string
  title: string
  icon: string
  order: number
}

/**
 * What the server says about itself: the providers (with how each is shown)
 * and the nodes. Loaded once after login; the overview draws its source
 * boards from `display` only, so a new provider appears without a client change.
 */
export const useMetaStore = defineStore('meta', () => {
  const providers = ref<ProviderInfo[]>([])
  const nodes = ref<Node[]>([])
  const version = ref('')
  const loaded = ref(false)
  const error = ref<unknown>(null)
  let inflight: Promise<void> | null = null

  async function load(force = false): Promise<void> {
    if (loaded.value && !force) return
    inflight ??= (async () => {
      try {
        const [p, n, h] = await Promise.all([
          api.providers(),
          api.nodes(),
          // The version is only for the sign-off line; never fail the page for it.
          api.healthz().catch(() => null),
        ])
        providers.value = p.items
        nodes.value = n.items
        version.value = h?.version ?? ''
        loaded.value = true
        error.value = null
      } catch (e) {
        error.value = e
      } finally {
        inflight = null
      }
    })()
    return inflight
  }

  function reset(): void {
    providers.value = []
    nodes.value = []
    version.value = ''
    loaded.value = false
    error.value = null
  }

  function provider(kind: string | undefined): ProviderInfo | undefined {
    return providers.value.find((p) => p.kind === kind)
  }

  /**
   * The board header of a provider kind. A kind the server did not list
   * (its provider is switched off, units remain) gets the same default the
   * server would give: upper-cased kind, order last.
   */
  function displayOf(kind: string): BoardDisplay {
    const p = provider(kind)
    if (p?.display) return { kind, ...p.display }
    return { kind, code: kind.toUpperCase().slice(0, 6), title: kind, icon: '', order: 1000 }
  }

  /** Name line of the logo: "<NODE> · NODE 01". The first node is the one this panel runs on. */
  const nodeLine = computed(() => {
    const idx = Math.max(
      0,
      nodes.value.findIndex((n) => n.self),
    )
    const n = nodes.value[idx]
    return n ? { name: n.name.toUpperCase(), index: idx + 1 } : null
  })

  /** "v0.4" from "v0.4.1-3-gabc"; a build without a release version ("b6c0e2e-dirty", "dev") by its first part. */
  const versionLabel = computed(() => {
    const m = /^v?(\d+\.\d+)/.exec(version.value)
    return m ? `v${m[1]}` : (version.value.split('-')[0] ?? '')
  })

  return {
    providers,
    nodes,
    version,
    versionLabel,
    loaded,
    error,
    load,
    reset,
    provider,
    displayOf,
    nodeLine,
  }
})
