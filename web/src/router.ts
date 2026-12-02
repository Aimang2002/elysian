import { createRouter, createWebHistory, type RouteLocationRaw } from 'vue-router'

import AppLayout from '@/shell/AppLayout.vue'
import { useSessionStore } from '@/stores/session'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/pages/LoginPage.vue'),
      meta: { public: true },
    },
    {
      path: '/',
      component: AppLayout,
      children: [
        { path: '', name: 'overview', component: () => import('@/pages/OverviewPage.vue') },
        { path: 'units', name: 'units', component: () => import('@/pages/UnitListPage.vue') },
        { path: 'units/new', name: 'unit-new', component: () => import('@/pages/UnitEditPage.vue') },
        {
          path: 'units/:node/:provider/:name/edit',
          name: 'unit-edit',
          component: () => import('@/pages/UnitEditPage.vue'),
          props: true,
        },
        {
          path: 'units/:node/:provider/:name',
          name: 'unit',
          component: () => import('@/pages/UnitDetailPage.vue'),
          props: true,
        },
        { path: 'inbox', name: 'inbox', component: () => import('@/pages/InboxPage.vue') },
        { path: 'alerts', name: 'alerts', component: () => import('@/pages/AlertsPage.vue') },
        {
          path: 'alerts/:id',
          name: 'alert',
          component: () => import('@/pages/AlertDetailPage.vue'),
          props: true,
        },
        { path: 'approvals', name: 'approvals', component: () => import('@/pages/ApprovalsPage.vue') },
        {
          path: 'approvals/:id',
          name: 'approval',
          component: () => import('@/pages/ApprovalDetailPage.vue'),
          props: true,
        },
        { path: 'jobs', name: 'jobs', component: () => import('@/pages/JobsPage.vue') },
        { path: 'jobs/:id', name: 'job', component: () => import('@/pages/JobDetailPage.vue'), props: true },
        { path: 'boots', name: 'boots', component: () => import('@/pages/BootsPage.vue') },
        {
          path: 'boots/:id',
          name: 'boot',
          component: () => import('@/pages/BootDetailPage.vue'),
          props: true,
        },
        { path: 'audit', name: 'audit', component: () => import('@/pages/AuditPage.vue') },
        { path: 'resources', name: 'resources', component: () => import('@/pages/ResourcesPage.vue') },
        { path: 'settings', name: 'settings', component: () => import('@/pages/SettingsPage.vue') },
        { path: ':rest(.*)*', name: 'notfound', component: () => import('@/pages/NotFoundPage.vue') },
      ],
    },
  ],
})

router.beforeEach(async (to) => {
  if (to.meta.public) return true
  const session = useSessionStore()
  let ok: boolean
  try {
    ok = await session.ensure()
  } catch {
    ok = false
  }
  return ok ? true : { name: 'login', query: { redirect: to.fullPath } }
})

/** Route of a unit detail page (ids are node/provider/name). */
export function unitRoute(id: string): RouteLocationRaw {
  const [node = '', provider = '', name = ''] = id.split('/')
  return { name: 'unit', params: { node, provider, name } }
}
