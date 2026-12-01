<script setup lang="ts">
// Connects the API wrapper to the UI (login redirect, confirmation dialog,
// CSRF token) and keeps the unit stream running while logged in.
import { watch } from 'vue'
import { useRouter } from 'vue-router'

import { setHttpHooks } from '@/api/http'
import { useAlertsStore } from '@/stores/alerts'
import { useApprovalsStore } from '@/stores/approvals'
import { useAutomationStore } from '@/stores/automation'
import { useConfirmStore } from '@/stores/confirm'
import { useDiscoveryStore } from '@/stores/discovery'
import { useJobsStore } from '@/stores/jobs'
import { useMetaStore } from '@/stores/meta'
import { useSparklinesStore } from '@/stores/sparklines'
import { useSessionStore } from '@/stores/session'
import { useUnitsStore } from '@/stores/units'

const router = useRouter()
const session = useSessionStore()
const units = useUnitsStore()
const confirm = useConfirmStore()
const jobs = useJobsStore()
const discovery = useDiscoveryStore()
const alerts = useAlertsStore()
const approvals = useApprovalsStore()
const automation = useAutomationStore()
const meta = useMetaStore()
const sparklines = useSparklinesStore()

setHttpHooks({
  onUnauthenticated: () => {
    session.clear()
    units.reset()
    const current = router.currentRoute.value
    if (current.name !== 'login') void router.push({ name: 'login', query: { redirect: current.fullPath } })
  },
  confirm: (names) => confirm.ask(names),
  csrfToken: () => {
    for (const part of document.cookie.split(';')) {
      const [k, ...v] = part.trim().split('=')
      if (k === 'ops_csrf') return decodeURIComponent(v.join('='))
    }
    return session.csrf
  },
})

watch(
  () => session.loggedIn,
  (inside) => {
    if (inside) {
      if (!units.loaded) void units.resync()
      units.connect()
      jobs.watchLive()
      discovery.watchLive()
      alerts.watchLive()
      approvals.watchLive()
      automation.watchLive()
      void alerts.load()
      void approvals.loadCount()
      void automation.load()
      void discovery.load()
      void meta.load()
    } else {
      jobs.unwatch()
      discovery.unwatch()
      alerts.unwatch()
      approvals.unwatch()
      automation.unwatch()
      units.reset()
      meta.reset()
      sparklines.reset()
    }
  },
  { immediate: true },
)
</script>

<template>
  <span hidden />
</template>
