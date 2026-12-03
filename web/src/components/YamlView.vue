<script setup lang="ts">
// A value as highlighted YAML, read-only (the configuration tab, the
// preflight). Colours are tokens, so it follows the theme.
import { computed } from 'vue'

import { highlightLine, toYaml } from '@/utils/yaml'

const props = defineProps<{ value: unknown }>()
const lines = computed(() => toYaml(props.value).trimEnd().split('\n').map(highlightLine))
</script>

<template>
  <pre class="yaml mono"><code><span v-for="(line, i) in lines" :key="i" class="row"><span
    v-for="(tok, j) in line" :key="j" :class="`y-${tok.kind}`">{{ tok.text }}</span>
</span></code></pre>
</template>

<style scoped>
.yaml {
  margin: 0;
  padding: 0.75rem 0.875rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--hover);
  font-size: var(--fs-sm);
  overflow-x: auto;
}
.y-key {
  color: var(--accent);
}
.y-string {
  color: var(--ok);
}
.y-number,
.y-bool {
  color: var(--warn);
}
.y-punct {
  color: var(--text-3);
}
</style>
