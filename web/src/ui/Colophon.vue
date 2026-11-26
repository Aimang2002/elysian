<script setup lang="ts">
// The monospace sign-off line at the bottom of a page.
</script>

<template>
  <footer class="colophon"><slot /></footer>
</template>

<style scoped>
.colophon {
  padding-top: 16px;
  font-family: var(--font-mono);
  font-size: var(--fs-mono-xs);
  letter-spacing: 0.2em;
  color: var(--text-3);
}
@media (max-width: 767px) {
  .colophon {
    padding-top: 6px;
    text-align: center;
    font-size: 10px;
  }
}
</style>
