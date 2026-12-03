<script setup lang="ts">
import { NButton } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import Card from '@/ui/Card.vue'
import Eyebrow from '@/ui/Eyebrow.vue'

const { t } = useI18n()
const code = '404'
</script>

<template>
  <Card class="nf" data-not-found>
    <div class="body">
      <Eyebrow>{{ code }}</Eyebrow>
      <h1 class="title">{{ t('notFound.title') }}</h1>
      <RouterLink :to="{ name: 'overview' }">
        <NButton>{{ t('common.backHome') }}</NButton>
      </RouterLink>
    </div>
  </Card>
</template>

<style scoped>
.body {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0.625rem;
  padding: 1.75rem 1.5rem;
}
.title {
  margin: 0;
  font-size: var(--fs-lg);
  font-weight: 600;
}
</style>
