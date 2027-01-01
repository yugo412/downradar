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
    alertEmail?: string
    alertLimit?: number | null
    alertUsed?: number
  }>(),
  {
    initial: null,
    submitLabel: 'Save',
    busy: false,
    error: '',
    alertEmail: '',
    alertLimit: null,
    alertUsed: 0,
  },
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
// New monitors get an active email alert by default. Editing an existing
// monitor never creates another alert, so the option is only shown on create.
const createAlert = ref(true)
const alertLimitReached = computed(
  () => props.alertLimit !== null && props.alertLimit !== undefined && (props.alertUsed ?? 0) >= props.alertLimit,
)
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
    createAlert: createAlert.value,
  })
}

function confirmPrivate() {
  confirmingPrivate.value = false
  submit()
}
</script>

<template>
  <form class="space-y-5" novalidate @submit.prevent="onSubmit">
    <div>
      <h2 class="text-sm font-bold tracking-tight">Monitor</h2>
      <p class="mt-1 text-xs text-base-content/45">
        A name for the monitor and who is allowed to see it.
      </p>
    </div>

    <label class="block text-xs font-semibold text-base-content/65">
      Monitor name
      <input
        v-model="name"
        type="text"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="e.g. example.com"
        maxlength="80"
        required
        @input="onNameInput"
      />
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        Filled in from the first URL's host until you type your own.
      </span>
      <span v-if="errors.name" role="alert" class="mt-1 block text-[11px] font-normal text-error">
        {{ errors.name }}
      </span>
    </label>

    <fieldset class="block">
      <legend class="text-xs font-semibold text-base-content/65">Visibility</legend>
      <div class="mt-1.5 grid gap-2 sm:grid-cols-2">
        <label
          class="flex cursor-pointer items-start gap-2.5 rounded-xl border border-base-300 bg-base-100 p-3 transition-colors"
          :class="visibility === 'private' ? 'border-primary bg-primary/5' : 'hover:bg-base-200/40'"
        >
          <input
            v-model="visibility"
            type="radio"
            value="private"
            name="monitor-visibility"
            class="radio radio-sm radio-primary mt-0.5"
          />
          <span>
            <span class="block text-sm font-medium">Private</span>
            <span class="mt-0.5 block text-xs text-base-content/50">Only you and staff can see it.</span>
          </span>
        </label>
        <label
          class="flex cursor-pointer items-start gap-2.5 rounded-xl border border-base-300 bg-base-100 p-3 transition-colors"
          :class="visibility === 'public' ? 'border-primary bg-primary/5' : 'hover:bg-base-200/40'"
        >
          <input
            v-model="visibility"
            type="radio"
            value="public"
            name="monitor-visibility"
            class="radio radio-sm radio-primary mt-0.5"
          />
          <span>
            <span class="block text-sm font-medium">Public</span>
            <span class="mt-0.5 block text-xs text-base-content/50">Shown on the board with a public page.</span>
          </span>
        </label>
      </div>
      <span v-if="errors.visibility" role="alert" class="mt-1 block text-xs text-error">
        {{ errors.visibility }}
      </span>
      <p
        v-if="goingPrivate"
        class="mt-2 rounded-xl border border-warning/40 bg-warning/10 p-3 text-xs leading-relaxed text-base-content/70"
      >
        Changing this monitor to private unsubscribes everyone else. Only you keep your alerts.
      </p>
    </fieldset>

    <fieldset v-if="!initial" class="rounded-xl border border-base-300 bg-base-100 p-3">
      <label class="flex cursor-pointer items-start gap-2.5">
        <input
          v-model="createAlert"
          type="checkbox"
          class="checkbox checkbox-sm checkbox-primary mt-0.5 shrink-0"
          name="monitor-create-alert"
        />
        <span class="min-w-0">
          <span class="block text-sm font-medium">Alert me when this monitor goes down</span>
          <span class="mt-0.5 block text-xs leading-relaxed text-base-content/50">
            We'll email {{ alertEmail || 'your account email' }} when this monitor changes status. You
            can add channels, pause or remove the alert later in
            <NuxtLink to="/alerts" class="font-semibold text-primary hover:underline">Alerts</NuxtLink>.
          </span>
        </span>
      </label>
      <p
        v-if="createAlert && alertLimitReached"
        role="status"
        class="mt-2 rounded-xl border border-warning/40 bg-warning/10 p-3 text-xs leading-relaxed text-base-content/70"
      >
        Your alert limit of {{ alertLimit }} is reached. The monitor will be created without an alert.
        <NuxtLink to="/alerts" class="font-semibold text-primary hover:underline">Manage alerts</NuxtLink>
      </p>
    </fieldset>

    <div class="border-t border-base-300/70 pt-5">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 class="text-sm font-bold tracking-tight">URLs to check</h2>
          <p class="mt-1 text-xs text-base-content/45">At least one component is needed.</p>
        </div>
      </div>

      <div class="mt-3 flex flex-col gap-3">
        <div
          v-for="(row, index) in rows"
          :key="row.key"
          class="rounded-xl border border-base-300 bg-base-200/25 p-3"
        >
          <div class="flex flex-col gap-2 sm:flex-row sm:items-start">
            <label class="block w-full text-xs font-semibold text-base-content/65 sm:w-48">
              Name
              <input
                v-model="row.name"
                type="text"
                class="input mt-1 h-9 w-full text-sm"
                placeholder="Home"
                maxlength="80"
                :aria-label="`Component ${index + 1} name`"
              />
            </label>
            <label class="block w-full text-xs font-semibold text-base-content/65">
              URL
              <input
                v-model="row.url"
                type="url"
                class="input mt-1 h-9 w-full font-mono text-sm"
                placeholder="https://example.com/health"
                maxlength="2048"
                :aria-label="`Component ${index + 1} URL`"
              />
            </label>
            <button
              type="button"
              class="btn btn-text btn-sm h-9 shrink-0 gap-1.5 px-2.5 text-error hover:bg-error/8 sm:mt-5"
              :disabled="rows.length <= 1"
              :title="rows.length <= 1 ? 'A monitor needs at least one component' : 'Remove component'"
              @click="removeRow(index)"
            >
              <AppIcon name="trash" class="size-3.5" />
              Remove
            </button>
          </div>
          <p v-if="errors.components[row.key]?.name" role="alert" class="mt-1 text-xs text-error">
            {{ errors.components[row.key]?.name }}
          </p>
          <p v-if="errors.components[row.key]?.url" role="alert" class="mt-1 text-xs text-error">
            {{ errors.components[row.key]?.url }}
          </p>

          <MonitorRequestFields class="mt-3" :config="row.config" :has-auth="row.hasAuth" />
        </div>
      </div>

      <p v-if="errors.componentCount" role="alert" class="mt-2 text-xs text-error">
        {{ errors.componentCount }}
      </p>
      <p v-if="errors.duplicate" role="alert" class="mt-2 text-xs text-error">
        {{ errors.duplicate }}
      </p>

      <button
        type="button"
        class="btn btn-outline btn-sm mt-3 h-9 gap-1.5 border-base-300 bg-base-100"
        @click="openAdd"
      >
        <AppIcon name="plus" class="size-3.5" />
        Add component
      </button>
    </div>

    <p v-if="error" role="alert" class="field-error">{{ error }}</p>

    <div class="flex flex-wrap items-center gap-2 border-t border-base-300/70 pt-4">
      <button type="submit" class="btn btn-primary btn-sm h-10 gap-1.5 px-4" :disabled="busy">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        <AppIcon v-else name="check" class="size-3.5" />
        {{ submitLabel }}
      </button>
      <button
        type="button"
        class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
    </div>

    <AppModal :open="adding" labelled-by="add-component-title" size="md" @close="adding = false">
      <div class="modal-header pb-1">
        <div>
          <h2 id="add-component-title" class="text-base font-bold tracking-tight">Add component</h2>
          <p class="mt-0.5 text-xs text-base-content/45">One URL and how it should be requested.</p>
        </div>
        <button
          type="button"
          class="btn btn-text btn-xs btn-circle h-7 w-7 text-base-content/40"
          aria-label="Close dialog"
          @click="adding = false"
        >
          <AppIcon name="x" class="size-4" />
        </button>
      </div>
      <div class="modal-body py-3">
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="block text-xs font-semibold text-base-content/65">
            Name
            <input
              v-model="addDraft.name"
              type="text"
              class="input mt-1 h-10 w-full text-sm"
              placeholder="Home"
              maxlength="80"
            />
          </label>
          <label class="block text-xs font-semibold text-base-content/65">
            URL
            <input
              v-model="addDraft.url"
              type="url"
              class="input mt-1 h-10 w-full font-mono text-sm"
              placeholder="https://example.com/health"
              maxlength="2048"
            />
          </label>
        </div>

        <MonitorRequestFields class="mt-3" :config="addDraft.config" :has-auth="addDraft.hasAuth" />

        <p v-if="addError" role="alert" class="mt-3 field-error">{{ addError }}</p>

        <div class="mt-4 flex flex-wrap items-center justify-end gap-2">
          <button
            type="button"
            class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
            @click="adding = false"
          >
            Cancel
          </button>
          <button type="button" class="btn btn-primary btn-sm h-9 gap-1.5" @click="saveAdd">
            <AppIcon name="check" class="size-3.5" />
            Add component
          </button>
        </div>
      </div>
    </AppModal>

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
