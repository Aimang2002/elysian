<script setup lang="ts">
// The monospace sign-off line at the bottom of a page.
</script>

<template>
  <footer class="colophon"><slot /></footer>
</template>

<style scoped>
.colophon {
  padding-top: 1rem;
  font-family: var(--font-mono);
  font-size: var(--fs-mono-xs);
  letter-spacing: 0.2em;
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .colophon {
    padding-top: 0.375rem;
    text-align: center;
    font-size: 0.625rem;
  }
}
</style>
