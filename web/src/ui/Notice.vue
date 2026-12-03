<script setup lang="ts">
// A short message inside a card or dialog: an error, a warning or a note.
// A soft fill and a border in the status colour; the words say what it is.
withDefaults(defineProps<{ tone?: 'danger' | 'warn' | 'info' }>(), { tone: 'danger' })
</script>

<template>
  <div class="notice" :class="`notice-${tone}`" :role="tone === 'danger' ? 'alert' : 'note'">
    <slot />
  </div>
</template>

<style scoped>
.notice {
  padding: 0.625rem 0.875rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  font-size: var(--fs-sm);
  line-height: 1.5;
  overflow-wrap: anywhere;
}
.notice-danger {
  border-color: var(--danger-line);
  background: var(--danger-soft);
}
.notice-warn {
  border-color: var(--warn-line);
  background: var(--warn-soft);
}
.notice-info {
  background: var(--hover);
}
</style>
