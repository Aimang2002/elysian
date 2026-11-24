<script setup lang="ts">
import { NAlert, NButton, NCard, NForm, NFormItem, NInput } from 'naive-ui'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { ApiError } from '@/api/http'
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
  <div class="login">
    <NCard :title="t('auth.title')" class="card">
      <NForm @submit.prevent="submit">
        <NFormItem :label="t('auth.username')">
          <NInput
            v-model:value="username"
            :input-props="{ autocomplete: 'username', autocapitalize: 'off' }"
          />
        </NFormItem>
        <NFormItem :label="t('auth.password')">
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            :input-props="{ autocomplete: 'current-password' }"
            @keyup.enter="submit"
          />
        </NFormItem>
        <NAlert v-if="failure" type="error" :show-icon="true" class="alert">{{ failure }}</NAlert>
        <NButton type="primary" block attr-type="submit" :loading="busy" @click="submit">{{
          t('auth.submit')
        }}</NButton>
      </NForm>
    </NCard>
  </div>
</template>

<style scoped>
.login {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  box-sizing: border-box;
}
.card {
  width: 100%;
  max-width: 380px;
}
.alert {
  margin-bottom: 12px;
}
</style>
