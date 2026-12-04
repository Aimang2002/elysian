<script setup lang="ts">
// ACCESS · 接入通道 (ADR-0013): the access path units — frpc and whatever
// else carries the way in — in their own board above every source board,
// with a lock mark. The main action is a restart with a watchdog; the
// closing actions follow the server's `access.closable`, so the interface
// never decides the deployment's level itself.
import { NButton, NIcon } from 'naive-ui'
import { LockClosedOutline } from '@vicons/ionicons5'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { UnitView } from '@/api/types'
import { present } from '@/status/present'
import { unitRoute } from '@/router'
import Card from '@/ui/Card.vue'
import CardHead from '@/ui/CardHead.vue'
import StatusDot from '@/ui/StatusDot.vue'
import { RouterLink } from 'vue-router'

const props = defineProps<{
  units: UnitView[]
  /** Near-hour CPU curves by unit id. */
  sparks: Record<string, ReadonlyArray<number | null>>
}>()
const emit = defineEmits<{ restart: [unit: UnitView] }>()
const { t } = useI18n()

const level = computed(() => props.units[0]?.access?.level ?? 'confirm')

function name(u: UnitView): string {
  return u.unit.metadata.title || u.unit.metadata.name
}

/** The state word, from the shared presentation (design guide section 5). */
function stateText(u: UnitView): string {
  const p = present(u)
  return t(p.label)
}
</script>

<template>
  <Card tone="warn" aria-labelledby="access-title" data-access-board :data-access-level="level">
    <CardHead code="ACCESS" tone="warn" :title="t('access.title')" title-id="access-title">
      <NIcon
        :component="LockClosedOutline"
        size="0.9375rem"
        :aria-label="t('access.locked')"
        data-access-lock
      />
      <span class="level" data-access-level-label>{{ t(`access.levels.${level}`) }}</span>
    </CardHead>
    <p class="hint">{{ t('access.hint') }}</p>
    <div
      v-for="u in units"
      :key="u.id"
      class="row"
      :data-access-unit="u.id"
      :data-closable="u.access?.closable ? '1' : '0'"
    >
      <StatusDot :tone="present(u).tone" />
      <div class="who">
        <RouterLink :to="unitRoute(u.id)" class="title">{{ name(u) }}</RouterLink>
        <span class="meta mono">{{ u.id }}</span>
      </div>
      <span class="state" :data-state="present(u).group">{{ stateText(u) }}</span>
      <NButton size="small" type="primary" class="restart" data-access-restart @click="emit('restart', u)">
        {{ t('access.restart') }}
      </NButton>
      <span v-if="u.access && !u.access.closable" class="note" data-access-blocked>
        {{
          u.access.close_blocked_reason === 'access_path_locked'
            ? t('access.blocked.locked')
            : t('access.blocked.needsPermission')
        }}
      </span>
    </div>
  </Card>
</template>

<style scoped>
.hint {
  margin: 0;
  padding: 0 1.25rem 0.5rem;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.level {
  font-size: var(--fs-xs);
  color: var(--text-3);
}
.row {
  display: grid;
  grid-template-columns: 0.5rem 1fr auto auto;
  align-items: center;
  gap: 0.75rem;
  padding: 0.625rem 1.25rem;
  border-top: 1px solid var(--line);
}
.who {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.title {
  font-size: var(--fs-md);
  font-weight: 600;
}
.meta {
  font-size: var(--fs-xs);
  color: var(--text-3);
  overflow-wrap: anywhere;
}
.state {
  font-size: var(--fs-xs);
  color: var(--text-3);
  white-space: nowrap;
}
.note {
  grid-column: 2 / -1;
  font-size: var(--fs-xs);
  color: var(--text-3);
}
@media (max-width: 47.9375em) {
  .row {
    grid-template-columns: 0.5rem 1fr auto;
  }
  /* The button stays on the first line, beside the name; the state and the
     note go below it. Without this the button falls into the dot column. */
  .restart {
    grid-column: 3;
    grid-row: 1;
  }
  .state {
    grid-column: 2 / -1;
  }
  .note {
    grid-column: 2 / -1;
  }
}
</style>
