<script setup lang="ts">
import type {
  AdminService,
  MonitorComponentDraft,
  MonitorFormPayload,
  Visibility,
} from '~/types/api'

const props = withDefaults(
  defineProps<{
    initial?: AdminService | null
    submitLabel?: string
    busy?: boolean
    error?: string
  }>(),
  { initial: null, submitLabel: 'Save', busy: false, error: '' },
)

const emit = defineEmits<{
  submit: [payload: MonitorFormPayload]
  cancel: []
}>()

interface Row {
  key: string
  sourceId?: string
  name: string
  url: string
  hasAuth: boolean
  config: ComponentConfigDraft
}

function emptyConfig(): ComponentConfigDraft {
  return {
    method: 'GET',
    intervalSeconds: 300,
    authType: 'none',
    authUsername: '',
    authPassword: '',
    authToken: '',
    headers: [],
    body: '',
    bodyType: 'application/json',
    timeoutMs: 10000,
  }
}

let nextRowKey = 1
function newRow(): Row {
  return { key: `new-${nextRowKey++}`, name: '', url: '', hasAuth: false, config: emptyConfig() }
}

const name = ref(props.initial?.name ?? '')
const visibility = ref<Visibility>(props.initial?.visibility ?? 'private')
const rows = ref<Row[]>(
  (props.initial?.monitorComponents ?? []).map((component) => ({
    key: component.sourceId,
    sourceId: component.sourceId,
    name: component.name,
    url: component.url,
    hasAuth: Boolean(component.hasAuth),
    config: {
      method: component.method || 'GET',
      intervalSeconds: component.intervalSeconds ?? props.initial?.pollIntervalSeconds ?? 300,
      authType: component.authType || 'none',
      authUsername: component.authUsername ?? '',
      authPassword: '',
      authToken: '',
      headers: (component.headers ?? []).map((name) => ({ name, value: '' })),
      body: component.body ?? '',
      bodyType: component.bodyType || 'application/json',
      timeoutMs: component.timeoutMs ?? 10000,
    },
  })),
)
if (!rows.value.length) rows.value = [newRow()]
const removedSourceIds = ref<string[]>([])

// Changing a public monitor to private takes it away from everybody but its
// owner, so the save asks first and says what happens to the other alerts.
const confirmingPrivate = ref(false)
const wasPublic = props.initial?.visibility === 'public'
const goingPrivate = computed(() => wasPublic && visibility.value === 'private')

// Name starts as the first URL's host until the person types their own. Edits
// keep the saved name; the URL no longer overwrites a name somebody wrote.
let nameTouched = Boolean(props.initial)
let lastNameWasAuto = false

function onNameInput() {
  nameTouched = true
  lastNameWasAuto = false
}

watch(
  () => rows.value[0]?.url,
  (url) => {
    if (nameTouched) return
    const host = monitorHostFromUrl(url ?? '')
    if (host) {
      name.value = host
      lastNameWasAuto = true
    } else if (lastNameWasAuto) {
      name.value = ''
      lastNameWasAuto = false
    }
  },
)

const adding = ref(false)
const addDraft = ref<Row>(newRow())
const addError = ref('')

function openAdd() {
  addDraft.value = newRow()
  addError.value = ''
  adding.value = true
}

function saveAdd() {
  const name = addDraft.value.name.trim()
  const url = addDraft.value.url.trim()
  if (!name) {
    addError.value = 'Name this component.'
    return
  }
  if (!url || !validHTTPURL(url)) {
    addError.value = 'Enter a full http or https URL, without credentials.'
    return
  }
  if (rows.value.some((row) => row.url.trim() === url)) {
    addError.value = 'That URL is already checked by this monitor.'
    return
  }
  addDraft.value.name = name
  addDraft.value.url = url
  rows.value.push(addDraft.value)
  adding.value = false
}

// The modal sits inside the monitor form, so Enter in a field would otherwise
// submit the monitor instead of adding the component being filled in.
function onAddKeydown(event: KeyboardEvent) {
  const target = event.target as HTMLElement | null
  if (target?.tagName === 'TEXTAREA') return
  event.preventDefault()
  saveAdd()
}

function removeRow(index: number) {
  if (rows.value.length <= 1) return
  const [removed] = rows.value.splice(index, 1)
  if (removed?.sourceId) removedSourceIds.value.push(removed.sourceId)
}

interface FormErrors {
  name?: string
  visibility?: string
  componentCount?: string
  components: Record<string, { name?: string; url?: string }>
  duplicate?: string
}

const errors = ref<FormErrors>({ components: {} })

function validHTTPURL(value: string): boolean {
  try {
    const parsed = new URL(value.trim())
    return (
      (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
      parsed.hostname !== '' &&
      parsed.username === '' &&
      parsed.password === ''
    )
  } catch {
    return false
  }
}

function validate(): boolean {
  const next: FormErrors = { components: {} }
  const trimmedName = name.value.trim()
  if (!trimmedName) next.name = 'Enter a name for this monitor.'
  else if (trimmedName.length > 80) next.name = 'Use at most 80 characters.'

  if (visibility.value !== 'public' && visibility.value !== 'private') {
    next.visibility = 'Choose public or private.'
  }
  if (rows.value.length === 0) {
    next.componentCount = 'Add at least one URL to check.'
  }

  const seen = new Map<string, number>()
  rows.value.forEach((row, index) => {
    const rowErrors: { name?: string; url?: string } = {}
    if (!row.name.trim()) rowErrors.name = 'Name this component.'
    const target = row.url.trim()
    if (!target) rowErrors.url = 'Enter an http or https URL.'
    else if (!validHTTPURL(target)) rowErrors.url = 'Use a full http or https URL, without credentials.'
    else {
      const first = seen.get(target)
      if (first !== undefined) {
        next.duplicate = 'Each component must check a different URL.'
        rowErrors.url = 'This URL is already checked above.'
      } else {
        seen.set(target, index)
      }
    }
    if (rowErrors.name || rowErrors.url) next.components[row.key] = rowErrors
  })

  errors.value = next
  return (
    !next.name &&
    !next.visibility &&
    !next.componentCount &&
    !next.duplicate &&
    Object.keys(next.components).length === 0
  )
}

function onSubmit() {
  if (!validate()) return
  if (goingPrivate.value) {
    confirmingPrivate.value = true
    return
  }
  submit()
}

function submit() {
  const components: MonitorComponentDraft[] = rows.value.map((row) => {
    const headers: Record<string, string> = {}
    for (const header of row.config.headers) {
      const headerName = header.name.trim()
      if (headerName) headers[headerName] = header.value
    }
    return {
      ...(row.sourceId ? { sourceId: row.sourceId } : {}),
      name: row.name.trim(),
      url: row.url.trim(),
      timeoutMs: row.config.timeoutMs,
      method: row.config.method,
      intervalSeconds: row.config.intervalSeconds || 300,
      authType: row.config.authType,
      authUsername: row.config.authUsername,
      authPassword: row.config.authPassword,
      authToken: row.config.authToken,
      headers,
      body: row.config.body,
      bodyType: row.config.bodyType,
    } satisfies MonitorComponentDraft
  })
  emit('submit', {
    name: name.value.trim(),
    visibility: visibility.value,
    pollIntervalSeconds: Math.min(...rows.value.map((row) => row.config.intervalSeconds || 300)),
    components,
    removedSourceIds: [...removedSourceIds.value],
  })
}

function confirmPrivate() {
  confirmingPrivate.value = false
  submit()
}
</script>

<template>
  <form class="flex flex-col gap-4" novalidate @submit.prevent="onSubmit">
    <label class="form-control w-full">
      <span class="label-text mb-1 text-sm font-medium">Monitor name</span>
      <input
        v-model="name"
        type="text"
        class="input input-bordered w-full"
        placeholder="e.g. example.com"
        maxlength="80"
        required
        @input="onNameInput"
      />
      <span class="label-text-alt mt-1 opacity-60">
        Filled in from the first URL's host until you type your own.
      </span>
      <span v-if="errors.name" role="alert" class="label-text-alt mt-1 text-error">
        {{ errors.name }}
      </span>
    </label>

    <fieldset class="form-control w-full">
      <legend class="label-text mb-2 text-sm font-medium">Visibility</legend>
      <div class="grid gap-2 sm:grid-cols-2">
        <label
          class="flex cursor-pointer items-start gap-2 rounded-box border border-base-300 p-3"
          :class="{ 'border-primary': visibility === 'private' }"
        >
          <input
            v-model="visibility"
            type="radio"
            value="private"
            name="monitor-visibility"
            class="radio radio-sm mt-0.5"
          />
          <span>
            <span class="block text-sm font-medium">Private</span>
            <span class="block text-xs opacity-70">Only you and staff can see it.</span>
          </span>
        </label>
        <label
          class="flex cursor-pointer items-start gap-2 rounded-box border border-base-300 p-3"
          :class="{ 'border-primary': visibility === 'public' }"
        >
          <input
            v-model="visibility"
            type="radio"
            value="public"
            name="monitor-visibility"
            class="radio radio-sm mt-0.5"
          />
          <span>
            <span class="block text-sm font-medium">Public</span>
            <span class="block text-xs opacity-70">Shown on the board with a public page.</span>
          </span>
        </label>
      </div>
      <span v-if="errors.visibility" role="alert" class="label-text-alt mt-1 text-error">
        {{ errors.visibility }}
      </span>
      <p
        v-if="goingPrivate"
        class="mt-2 rounded-box border border-warning/40 bg-warning/10 p-3 text-xs"
      >
        Changing this monitor to private unsubscribes everyone else. Only you keep your alerts.
      </p>
    </fieldset>

    <div class="form-control w-full">
      <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
        <span class="label-text text-sm font-medium">URLs to check</span>
        <span class="text-xs opacity-60">At least one component is needed.</span>
      </div>

      <div class="flex flex-col gap-3">
        <div
          v-for="(row, index) in rows"
          :key="row.key"
          class="rounded-box border border-base-300 p-3"
        >
          <div class="flex flex-col gap-2 sm:flex-row sm:items-start">
            <label class="form-control w-full sm:w-48">
              <span class="label-text mb-1 text-xs">Name</span>
              <input
                v-model="row.name"
                type="text"
                class="input input-bordered input-sm w-full"
                placeholder="Home"
                maxlength="80"
                :aria-label="`Component ${index + 1} name`"
              />
            </label>
            <label class="form-control w-full">
              <span class="label-text mb-1 text-xs">URL</span>
              <input
                v-model="row.url"
                type="url"
                class="input input-bordered input-sm w-full font-mono"
                placeholder="https://example.com/health"
                maxlength="2048"
                :aria-label="`Component ${index + 1} URL`"
              />
            </label>
            <button
              type="button"
              class="btn btn-ghost btn-sm mt-0 shrink-0 text-error sm:mt-6"
              :disabled="rows.length <= 1"
              :title="rows.length <= 1 ? 'A monitor needs at least one component' : 'Remove component'"
              @click="removeRow(index)"
            >
              Remove
            </button>
          </div>
          <p v-if="errors.components[row.key]?.name" role="alert" class="mt-1 text-xs text-error">
            {{ errors.components[row.key]?.name }}
          </p>
          <p v-if="errors.components[row.key]?.url" role="alert" class="mt-1 text-xs text-error">
            {{ errors.components[row.key]?.url }}
          </p>

          <MonitorRequestFields
            class="mt-3"
            :config="row.config"
            :has-auth="row.hasAuth"
          />
        </div>
      </div>

      <p v-if="errors.componentCount" role="alert" class="mt-1 text-xs text-error">
        {{ errors.componentCount }}
      </p>
      <p v-if="errors.duplicate" role="alert" class="mt-1 text-xs text-error">
        {{ errors.duplicate }}
      </p>

      <button type="button" class="btn btn-outline btn-sm mt-3 self-start" @click="openAdd">
        Add component
      </button>
    </div>

    <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>

    <div class="flex items-center justify-end gap-2 pt-1">
      <button type="button" class="btn btn-ghost btn-sm" :disabled="busy" @click="emit('cancel')">
        Cancel
      </button>
      <button type="submit" class="btn btn-primary btn-sm" :disabled="busy">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        {{ submitLabel }}
      </button>
    </div>


    <div
      v-if="adding"
      class="fixed inset-0 z-50 overflow-y-auto bg-black/50 p-4"
      role="dialog"
      aria-modal="true"
      @click.self="adding = false"
      @keydown.enter="onAddKeydown"
    >
      <div class="mx-auto my-8 w-full max-w-2xl rounded-box border border-base-300 bg-base-100 shadow-xl">
        <div class="flex items-center justify-between border-b border-base-300 px-5 py-3">
          <h2 class="text-lg font-semibold">Add component</h2>
          <button type="button" class="btn btn-ghost btn-sm" aria-label="Close" @click="adding = false">
            ✕
          </button>
        </div>
        <div class="p-5">
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="form-control w-full">
              <span class="label-text mb-1 text-sm font-medium">Name</span>
              <input
                v-model="addDraft.name"
                type="text"
                class="input input-bordered w-full"
                placeholder="Home"
                maxlength="80"
              />
            </label>
            <label class="form-control w-full">
              <span class="label-text mb-1 text-sm font-medium">URL</span>
              <input
                v-model="addDraft.url"
                type="url"
                class="input input-bordered w-full font-mono"
                placeholder="https://example.com/health"
                maxlength="2048"
              />
            </label>
          </div>

          <MonitorRequestFields
            class="mt-3"
            :config="addDraft.config"
            :has-auth="addDraft.hasAuth"
          />

          <p v-if="addError" role="alert" class="mt-3 text-sm text-error">{{ addError }}</p>

          <div class="mt-4 flex justify-end gap-2">
            <button type="button" class="btn btn-ghost btn-sm" @click="adding = false">
              Cancel
            </button>
            <button type="button" class="btn btn-primary btn-sm" @click="saveAdd">
              Add component
            </button>
          </div>
        </div>
      </div>
    </div>

    <ConfirmDialog
      v-if="confirmingPrivate"
      heading="Make this monitor private?"
      message="Everyone else who follows this monitor will be unsubscribed. Only your alerts stay."
      confirm-label="Make private"
      :busy="busy"
      @cancel="confirmingPrivate = false"
      @confirm="confirmPrivate"
    />
  </form>
</template>
