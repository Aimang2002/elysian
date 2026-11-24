<script setup lang="ts">
import { NButton, NResult } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

const { t } = useI18n()
</script>

<template>
  <div class="page">
    <NResult status="404" :title="t('notFound.title')">
      <template #footer>
        <RouterLink :to="{ name: 'overview' }">
          <NButton>{{ t('common.backHome') }}</NButton>
        </RouterLink>
      </template>
    </NResult>
  </div>
</template>
