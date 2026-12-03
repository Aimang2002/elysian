<script setup lang="ts">
import { NButton, NForm, NFormItem, NInput } from 'naive-ui'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { ApiError } from '@/api/http'
import OrbitLogo from '@/shell/OrbitLogo.vue'
import ThemeToggle from '@/shell/ThemeToggle.vue'
import { useSessionStore } from '@/stores/session'
import { errorMessage } from '@/utils/errors'

const { t, te } = useI18n()
const session = useSessionStore()
const router = useRouter()
const route = useRoute()
const username = ref('')
const password = ref('')
const busy = ref(false)
const failure = ref('')
const word = 'OPERATIONS'

async function submit(): Promise<void> {
  if (!username.value || !password.value) {
    failure.value = t('auth.required')
    return
  }
  busy.value = true
  failure.value = ''
  try {
    await session.login(username.value, password.value)
    password.value = ''
    const target =
      typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/')
        ? route.query.redirect
        : '/'
    await router.replace(target)
  } catch (e) {
    if (e instanceof ApiError && e.code === 'unauthenticated') failure.value = t('auth.failed')
    else if (e instanceof ApiError && e.code === 'login_locked') {
      const secs = e.details?.retry_after_seconds
      failure.value = typeof secs === 'number' ? t('auth.locked', { seconds: secs }) : t('auth.lockedNoTime')
    } else failure.value = errorMessage(e, t, te)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login" data-login>
    <div class="corner"><ThemeToggle /></div>
    <main class="glass" :aria-label="t('auth.title')">
      <div class="brand">
        <OrbitLogo :size="40" />
        <span class="names">
          <span class="word">{{ word }}</span>
          <span class="sub">{{ t('auth.signIn') }}</span>
        </span>
      </div>
      <NForm class="form" @submit.prevent="submit">
        <NFormItem :label="t('auth.username')">
          <NInput
            v-model:value="username"
            size="large"
            :input-props="{ autocomplete: 'username', autocapitalize: 'off' }"
          />
        </NFormItem>
        <NFormItem :label="t('auth.password')">
          <NInput
            v-model:value="password"
            size="large"
            type="password"
            show-password-on="click"
            :input-props="{ autocomplete: 'current-password' }"
            @keyup.enter="submit"
          />
        </NFormItem>
        <p v-if="failure" class="failure" role="alert" data-login-error>{{ failure }}</p>
        <NButton type="primary" size="large" block attr-type="submit" :loading="busy" @click="submit">{{
          t('auth.submit')
        }}</NButton>
      </NForm>
    </main>
  </div>
</template>

<style scoped>
.login {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  padding: 1rem;
}
.corner {
  position: absolute;
  top: 1rem;
  right: 1rem;
}
.glass {
  width: 100%;
  max-width: 23.75rem;
  padding: 1.75rem 1.75rem 1.5rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--glass);
  backdrop-filter: blur(14px) saturate(1.2);
}
@supports not (backdrop-filter: blur(1px)) {
  .glass {
    background: var(--card);
  }
}
.brand {
  display: flex;
  align-items: center;
  gap: 0.875rem;
  margin-bottom: 1.375rem;
}
.names {
  display: flex;
  flex-direction: column;
  line-height: 1.2;
}
.word {
  font-family: var(--font-mono);
  font-size: 0.9375rem;
  font-weight: 600;
  letter-spacing: 0.28em;
}
.sub {
  font-size: var(--fs-sm);
  color: var(--text-3);
}
.failure {
  margin: 0 0 0.75rem;
  font-size: var(--fs-sm);
  color: var(--danger);
}
@media (max-width: 47.9375em) {
  .glass {
    padding: 1.375rem 1.125rem 1.25rem;
  }
}
</style>
