<script setup lang="ts">
// The account button of the top bar: who is signed in, and sign out.
import { NDropdown, type DropdownOption } from 'naive-ui'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { useSessionStore } from '@/stores/session'
import { useUnitsStore } from '@/stores/units'

const { t } = useI18n()
const session = useSessionStore()
const units = useUnitsStore()
const router = useRouter()

const name = computed(() => session.me?.principal.name ?? '')
const options = computed<DropdownOption[]>(() => [
  { key: 'who', label: t('auth.signedInAs', { name: name.value }), disabled: true },
  { key: 'd1', type: 'divider' },
  { key: 'logout', label: t('auth.logout') },
])

async function onSelect(key: string): Promise<void> {
  if (key !== 'logout') return
  units.reset()
  await session.logout()
  await router.push({ name: 'login' })
}
</script>

<template>
  <NDropdown :options="options" trigger="click" placement="bottom-end" @select="onSelect">
    <button type="button" class="account" :aria-label="t('auth.signedInAs', { name })" data-account>
      {{ name || t('auth.account') }}
    </button>
  </NDropdown>
</template>

<style scoped>
.account {
  height: 2rem;
  max-width: 10rem;
  padding: 0 0.75rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  border: 1px solid var(--line-2);
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--text-2);
  font: inherit;
  font-size: var(--fs-sm);
  cursor: pointer;
  transition:
    color var(--ease),
    background var(--ease);
}
.account:hover {
  color: var(--text);
  background: var(--hover);
}
</style>
