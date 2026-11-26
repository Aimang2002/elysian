<script setup lang="ts">
// The glass card every page is built from: a 1px border, no shadow. A
// warn or danger card carries its status colour on the border.
withDefaults(defineProps<{ tone?: 'default' | 'warn' | 'danger'; as?: string }>(), {
  tone: 'default',
  as: 'section',
})
</script>

<template>
  <component :is="as" class="card" :class="`card-${tone}`"><slot /></component>
</template>

<style scoped>
.card {
  border: 1px solid var(--line-2);
  border-radius: var(--r-lg);
  background: var(--card);
  overflow: hidden;
  min-width: 0;
}
.card-warn {
  border-color: var(--warn-line);
}
.card-danger {
  border-color: var(--danger-line);
}
</style>
