<script setup lang="ts">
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
  padding: 12px;
  border: 1px solid var(--ops-border);
  border-radius: 6px;
  background: var(--ops-surface);
  font-size: 13px;
  overflow-x: auto;
}
</style>
