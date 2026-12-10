<script setup lang="ts">
// Group definitions (groups.d): create, edit title and description,
// reorder by dragging or with the arrows, delete. Deleting a group never
// changes a unit.
import { NButton, NForm, NFormItem, NIcon, NInput, NModal, NSpace, NTag, useMessage } from 'naive-ui'
import { ArrowDownOutline, ArrowUpOutline, ReorderThreeOutline } from '@vicons/ionicons5'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { api } from '@/api/client'
import { ApiError } from '@/api/http'
import type { FieldError, Group } from '@/api/types'
import StateView from '@/components/StateView.vue'
import { useUnitsStore } from '@/stores/units'
import { errorMessage } from '@/utils/errors'
import { fieldErrorText } from '@/utils/messages'

const { t, te } = useI18n()
const message = useMessage()
const units = useUnitsStore()
const route = useRoute()
const router = useRouter()

const items = ref<Group[]>([])
const loading = ref(true)
const error = ref<unknown>(null)
const busy = ref(false)

const defined = computed(() => items.value.filter((g) => g.defined))
const undefinedNames = computed(() =>
  items.value.filter((g) => !g.defined && g.name !== '').map((g) => g.name),
)

async function load(): Promise<void> {
  try {
    items.value = (await api.listGroups()).items
    error.value = null
  } catch (e) {
    error.value = e
  } finally {
    loading.value = false
  }
}

async function done(msg: string): Promise<void> {
  message.success(msg)
  await load()
  void units.refreshOverview()
}

// --- ordering --------------------------------------------------------------

async function saveOrder(list: Group[]): Promise<void> {
  busy.value = true
  try {
    for (const [i, g] of list.entries()) {
      const order = (i + 1) * 10
      if (g.order === order) continue
      await api.putGroup(g.name, {
        metadata: { name: g.name, title: g.title || undefined },
        spec: { order, description: g.description || undefined },
      })
    }
    await done(t('groups.saved'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
    await load()
  } finally {
    busy.value = false
  }
}

function move(from: number, to: number): void {
  const list = [...defined.value]
  if (to < 0 || to >= list.length || from === to) return
  const [g] = list.splice(from, 1)
  list.splice(to, 0, g!)
  // Show the new order at once; the save confirms it.
  items.value = [...list, ...items.value.filter((x) => !x.defined)]
  void saveOrder(list)
}

const dragFrom = ref<number | null>(null)
function onDrop(to: number): void {
  if (dragFrom.value !== null) move(dragFrom.value, to)
  dragFrom.value = null
}

// --- create / edit ---------------------------------------------------------

const editing = ref<{ name: string; title: string; description: string; isNew: boolean } | null>(null)
const formErrors = ref<Record<string, string>>({})
const formError = ref('')

function openCreate(name = ''): void {
  editing.value = { name, title: '', description: '', isNew: true }
  formErrors.value = {}
  formError.value = ''
}
function openEdit(g: Group): void {
  editing.value = { name: g.name, title: g.title ?? '', description: g.description ?? '', isNew: false }
  formErrors.value = {}
  formError.value = ''
}

async function save(): Promise<void> {
  const e = editing.value
  if (!e) return
  busy.value = true
  formErrors.value = {}
  formError.value = ''
  try {
    const current = items.value.find((g) => g.name === e.name && g.defined)
    const order = current?.order ?? (defined.value.length + 1) * 10
    await api.putGroup(e.name.trim(), {
      metadata: { name: e.name.trim(), title: e.title.trim() || undefined },
      spec: { order, description: e.description.trim() || undefined },
    })
    editing.value = null
    await done(t('groups.saved'))
  } catch (err) {
    if (err instanceof ApiError && err.code === 'validation_failed') {
      for (const f of (err.details?.fields as FieldError[] | undefined) ?? []) {
        formErrors.value[f.field ?? ''] = fieldErrorText(f, t, te)
      }
    } else formError.value = errorMessage(err, t, te)
  } finally {
    busy.value = false
  }
}

// --- delete ----------------------------------------------------------------

const deleting = ref<Group | null>(null)
async function remove(): Promise<void> {
  const g = deleting.value
  if (!g) return
  busy.value = true
  try {
    await api.deleteGroup(g.name)
    deleting.value = null
    await done(t('groups.deleted'))
  } catch (e) {
    message.error(errorMessage(e, t, te))
  } finally {
    busy.value = false
  }
}

// ?group=new (the units page's 新建分组) opens the create form once; the
// query is dropped so a reload does not open it again.
onMounted(async () => {
  await load()
  if (route.query.group === 'new') {
    openCreate()
    void router.replace({ query: { ...route.query, group: undefined } })
  }
})
</script>

<template>
  <div data-group-settings>
    <p class="tone-muted hint">{{ t('groups.hint') }}</p>
    <StateView :loading="loading" :error="error" @retry="load">
      <p v-if="defined.length === 0" class="tone-muted">{{ t('groups.empty') }}</p>
      <p v-else class="tone-muted small">{{ t('groups.dragHint') }}</p>
      <ol class="list">
        <li
          v-for="(g, i) in defined"
          :key="g.name"
          class="row"
          :class="{ dragging: dragFrom === i }"
          draggable="true"
          :data-group-row="g.name"
          @dragstart="dragFrom = i"
          @dragend="dragFrom = null"
          @dragover.prevent
          @drop.prevent="onDrop(i)"
        >
          <NIcon
            :component="ReorderThreeOutline"
            class="handle tone-muted"
            size="1.125rem"
            aria-hidden="true"
          />
          <div class="info">
            <div>
              <strong>{{ g.title || g.name }}</strong>
              <span class="mono tone-muted name">{{ g.name }}</span>
              <span class="tone-muted small">{{ t('groups.unitsCount', { count: g.counts.total }) }}</span>
            </div>
            <div v-if="g.description" class="tone-muted small">{{ g.description }}</div>
          </div>
          <NSpace :size="2" class="tools">
            <NButton
              quaternary
              size="tiny"
              :disabled="busy || i === 0"
              :title="t('groups.moveUp')"
              :data-group-up="g.name"
              @click="move(i, i - 1)"
            >
              <template #icon><NIcon :component="ArrowUpOutline" /></template>
            </NButton>
            <NButton
              quaternary
              size="tiny"
              :disabled="busy || i === defined.length - 1"
              :title="t('groups.moveDown')"
              :data-group-down="g.name"
              @click="move(i, i + 1)"
            >
              <template #icon><NIcon :component="ArrowDownOutline" /></template>
            </NButton>
            <NButton size="tiny" :data-group-edit="g.name" @click="openEdit(g)">{{
              t('groups.edit')
            }}</NButton>
            <NButton size="tiny" type="error" ghost :data-group-delete="g.name" @click="deleting = g">{{
              t('groups.delete')
            }}</NButton>
          </NSpace>
        </li>
      </ol>
      <div v-if="undefinedNames.length" class="undefined">
        <span class="tone-muted small">{{ t('groups.undefinedNames') }}</span>
        <NTag
          v-for="n in undefinedNames"
          :key="n"
          size="small"
          class="undef"
          :data-group-undefined="n"
          @click="openCreate(n)"
          >{{ n }}</NTag
        >
      </div>
      <NButton size="small" data-group-create @click="openCreate()">{{ t('groups.create') }}</NButton>
    </StateView>

    <NModal
      :show="editing !== null"
      preset="card"
      :title="editing?.isNew ? t('groups.create') : t('groups.edit')"
      style="max-width: 28.75rem"
      @update:show="(v: boolean) => !v && (editing = null)"
    >
      <NForm v-if="editing" label-placement="top" data-group-form @submit.prevent="save">
        <NFormItem
          :label="t('groups.name')"
          :feedback="formErrors['metadata.name'] ?? t('groups.nameHint')"
          :validation-status="formErrors['metadata.name'] ? 'error' : undefined"
        >
          <NInput v-model:value="editing.name" :disabled="!editing.isNew" class="mono" data-group-name />
        </NFormItem>
        <NFormItem
          :label="t('groups.titleLabel')"
          :feedback="formErrors['metadata.title']"
          :validation-status="formErrors['metadata.title'] ? 'error' : undefined"
        >
          <NInput v-model:value="editing.title" data-group-title />
        </NFormItem>
        <NFormItem :label="t('groups.description')">
          <NInput v-model:value="editing.description" type="textarea" :autosize="{ minRows: 2 }" />
        </NFormItem>
        <p v-if="formError" class="error" role="alert">{{ formError }}</p>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="editing = null">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="busy" data-group-save @click="save">{{
            t('common.save')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal
      :show="deleting !== null"
      preset="card"
      :title="t('groups.delete')"
      style="max-width: 26.25rem"
      @update:show="(v: boolean) => !v && (deleting = null)"
    >
      <p data-group-delete-dialog>
        {{
          t('groups.deleteConfirm', {
            name: deleting?.title || deleting?.name,
            count: deleting?.counts.total ?? 0,
          })
        }}
      </p>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="deleting = null">{{ t('common.cancel') }}</NButton>
          <NButton type="error" :loading="busy" data-group-delete-confirm @click="remove">{{
            t('groups.delete')
          }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped>
.hint {
  margin: 0 0 0.625rem;
}
.error {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--danger);
}
.small {
  font-size: 0.78125rem;
}
.list {
  list-style: none;
  margin: 0 0 0.75rem;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}
.row {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  padding: 0.5rem 0.625rem;
  border: 1px solid var(--line-2);
  border-radius: var(--r-md);
  background: var(--hover);
}
.row.dragging {
  opacity: 0.5;
}
.handle {
  cursor: grab;
}
.info {
  flex: 1;
  min-width: 0;
}
.name {
  margin: 0 0.5rem;
  font-size: var(--fs-xs);
}
.undefined {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.375rem;
  margin-bottom: 0.75rem;
}
.undef {
  cursor: pointer;
}
@media (max-width: 40em) {
  .row {
    flex-wrap: wrap;
  }
  .tools {
    width: 100%;
    justify-content: flex-end;
  }
}
</style>
