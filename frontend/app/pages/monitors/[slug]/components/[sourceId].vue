<script setup lang="ts">
import type {
  ComponentConfigDraft,
  MonitorComponentDetail,
  PollRun,
} from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Component', robots: 'noindex, nofollow' })

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))
const sourceId = computed(() => String(route.params.sourceId ?? ''))

const component = ref<MonitorComponentDetail | null>(null)
const runs = ref<PollRun[]>([])
const loading = ref(true)
const error = ref('')
const actionError = ref('')
const pausing = ref(false)
let openedFromQuery = false

async function load() {
  loading.value = true
  error.value = ''

  try {
    const [detail, log] = await Promise.all([
      $fetch<{ component: MonitorComponentDetail }>(
        `/api/v1/monitors/${slug.value}/components/${sourceId.value}`,
      ),
      $fetch<{ runs: PollRun[] }>(
        `/api/v1/monitors/${slug.value}/components/${sourceId.value}/runs?limit=50`,
      ),
    ])
    component.value = detail.component
    runs.value = log.runs
    if (!openedFromQuery && route.query.edit === '1') {
      openedFromQuery = true
      openEdit()
    }
  } catch (err) {
    error.value = apiError(err, 'Could not load this component.')
  } finally {
    loading.value = false
  }
}

onMounted(load)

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

const editing = ref(false)
const editName = ref('')
const editUrl = ref('')
const editConfig = ref<ComponentConfigDraft>(emptyConfig())
const saving = ref(false)
const saveError = ref('')

function openEdit() {
  const current = component.value
  if (!current) return
  editName.value = current.name
  editUrl.value = current.url
  editConfig.value = {
    method: current.method || 'GET',
    intervalSeconds: current.intervalSeconds ?? current.monitorIntervalSeconds ?? 300,
    authType: current.authType || 'none',
    authUsername: current.authUsername ?? '',
    authPassword: '',
    authToken: '',
    headers: (current.headers ?? []).map((name) => ({ name, value: '' })),
    body: current.body ?? '',
    bodyType: current.bodyType || 'application/json',
    timeoutMs: current.timeoutMs || 10000,
  }
  saveError.value = ''
  editing.value = true
}

async function save() {
  saving.value = true
  saveError.value = ''

  const headers: Record<string, string> = {}
  for (const header of editConfig.value.headers) {
    const name = header.name.trim()
    if (name) headers[name] = header.value
  }

  try {
    await $fetch(`/api/v1/monitors/${slug.value}/components/${sourceId.value}`, {
      method: 'PATCH',
      body: {
        name: editName.value,
        url: editUrl.value,
        timeoutMs: editConfig.value.timeoutMs,
        method: editConfig.value.method,
        intervalSeconds: editConfig.value.intervalSeconds || 300,
        authType: editConfig.value.authType,
        authUsername: editConfig.value.authUsername,
        authPassword: editConfig.value.authPassword,
        authToken: editConfig.value.authToken,
        headers,
        body: editConfig.value.body,
        bodyType: editConfig.value.bodyType,
      },
    })
    editing.value = false
    await load()
  } catch (err) {
    saveError.value = apiError(err)
  } finally {
    saving.value = false
  }
}

const removing = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function togglePause() {
  if (!component.value) return
  pausing.value = true
  actionError.value = ''

  try {
    await $fetch(`/api/v1/monitors/${slug.value}`, {
      method: 'PATCH',
      body: { paused: !component.value.monitorPaused },
    })
    await load()
  } catch (err) {
    actionError.value = apiError(err, 'Could not change checks.')
  } finally {
    pausing.value = false
  }
}

async function remove() {
  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/monitors/${slug.value}/components/${sourceId.value}`, {
      method: 'DELETE',
    })
    await navigateTo(`/manage/services/${slug.value}`)
  } catch (err) {
    removeError.value = apiError(err, 'Could not delete this component.')
  } finally {
    removeBusy.value = false
  }
}

function intervalLabel(current: MonitorComponentDetail): string {
  return monitorIntervalLabel(current.intervalSeconds ?? current.monitorIntervalSeconds)
}

function authLabel(current: MonitorComponentDetail): string {
  if (current.authType === 'basic') {
    return current.authUsername ? `Basic (${current.authUsername})` : 'Basic'
  }
  if (current.authType === 'bearer') return 'Bearer token'
  return 'None'
}
</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <div class="breadcrumbs text-sm" aria-label="Breadcrumb">
      <ul>
        <li><NuxtLink to="/monitors">All monitors</NuxtLink></li>
        <li v-if="component">
          <NuxtLink :to="`/manage/services/${slug}`">{{ component.monitorName }}</NuxtLink>
        </li>
        <li v-if="component">{{ component.name }}</li>
      </ul>
    </div>

    <div v-if="loading" class="flex justify-center py-16">
      <span class="loading loading-spinner" />
    </div>

    <AlertBox v-else-if="error" tone="error" title="Could not load this component" class="mt-6">
      {{ error }}
    </AlertBox>

    <template v-else-if="component">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-3">
            <h1 class="text-2xl font-bold tracking-tight sm:text-3xl">{{ component.name }}</h1>
            <StatusBadge v-if="component.status" :status="component.status" size="sm" />
          </div>
          <a
            :href="component.url"
            target="_blank"
            rel="noreferrer"
            class="link link-hover text-sm break-all opacity-70"
          >
            {{ component.url }}
          </a>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn btn-ghost btn-sm" @click="openEdit">
            Edit
          </button>
          <ComponentMenu
            :name="component.name"
            :paused="component.monitorPaused"
            :busy="pausing"
            @pause="togglePause"
            @remove="removing = true"
          />
        </div>
      </header>

      <AlertBox v-if="actionError" tone="error" title="Could not change this component" class="mb-4">
        {{ actionError }}
      </AlertBox>

      <div v-if="editing" class="mb-8 rounded-box border border-base-300 bg-base-100 p-5 shadow-sm">
        <h2 class="text-lg font-semibold">Edit component</h2>
        <div class="mt-4 grid gap-3 sm:grid-cols-2">
          <label class="form-control w-full">
            <span class="label-text mb-1 text-sm font-medium">Name</span>
            <input v-model="editName" type="text" class="input input-bordered w-full" maxlength="80" />
          </label>
          <label class="form-control w-full">
            <span class="label-text mb-1 text-sm font-medium">URL</span>
            <input v-model="editUrl" type="url" class="input input-bordered w-full font-mono" maxlength="2048" />
          </label>
        </div>
        <MonitorRequestFields
          class="mt-3"
          :config="editConfig"
          :has-auth="component.hasAuth"
        />
        <p v-if="saveError" role="alert" class="mt-3 text-sm text-error">{{ saveError }}</p>
        <div class="mt-4 flex justify-end gap-2">
          <button type="button" class="btn btn-ghost btn-sm" :disabled="saving" @click="editing = false">
            Cancel
          </button>
          <button type="button" class="btn btn-primary btn-sm" :disabled="saving" @click="save">
            <span v-if="saving" class="loading loading-spinner loading-xs" />
            Save changes
          </button>
        </div>
      </div>

      <section class="mb-8 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <div class="rounded-box border border-base-300 bg-base-100 p-4">
          <p class="text-xs uppercase tracking-wide opacity-50">Total requests</p>
          <p class="mt-1 text-2xl font-semibold tabular-nums">{{ component.stats.total }}</p>
        </div>
        <div class="rounded-box border border-base-300 bg-base-100 p-4">
          <p class="text-xs uppercase tracking-wide opacity-50">Succeeded</p>
          <p class="mt-1 text-2xl font-semibold tabular-nums text-success">
            {{ component.stats.succeeded }}
          </p>
        </div>
        <div class="rounded-box border border-base-300 bg-base-100 p-4">
          <p class="text-xs uppercase tracking-wide opacity-50">Failed</p>
          <p class="mt-1 text-2xl font-semibold tabular-nums text-error">
            {{ component.stats.failed }}
          </p>
        </div>
        <div class="rounded-box border border-base-300 bg-base-100 p-4">
          <p class="text-xs uppercase tracking-wide opacity-50">Last duration</p>
          <p class="mt-1 text-2xl font-semibold tabular-nums">
            <template v-if="component.stats.lastDurationMs != null">
              {{ component.stats.lastDurationMs }} ms
            </template>
            <template v-else>—</template>
          </p>
        </div>
      </section>

      <section class="mb-8 rounded-box border border-base-300 bg-base-100 p-5 shadow-sm">
        <h2 class="text-lg font-semibold">Configuration</h2>
        <dl class="mt-4 grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Method</dt>
            <dd class="mt-0.5 font-mono">{{ component.method || 'GET' }}</dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Interval</dt>
            <dd class="mt-0.5">{{ intervalLabel(component) }}</dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Timeout</dt>
            <dd class="mt-0.5">{{ component.timeoutMs }} ms</dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Auth</dt>
            <dd class="mt-0.5">{{ authLabel(component) }}</dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Headers</dt>
            <dd class="mt-0.5 font-mono text-xs">
              {{ component.headers?.length ? component.headers.join(', ') : 'None' }}
            </dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Next check</dt>
            <dd class="mt-0.5">
              <LocalTime v-if="component.nextCheckAt" :at="component.nextCheckAt" />
              <span v-else class="opacity-60">Not scheduled</span>
            </dd>
          </div>
          <div>
            <dt class="text-xs uppercase tracking-wide opacity-50">Last check</dt>
            <dd class="mt-0.5">
              <LocalTime
                v-if="component.stats.lastCheckedAt || component.lastCheckedAt"
                :at="component.stats.lastCheckedAt || component.lastCheckedAt!"
              />
              <span v-else class="opacity-60">Never</span>
            </dd>
          </div>
          <div v-if="component.hasBody">
            <dt class="text-xs uppercase tracking-wide opacity-50">Body</dt>
            <dd class="mt-0.5">
              <span class="text-xs opacity-60">{{ component.bodyType }}</span>
              <pre class="mt-1 overflow-x-auto rounded-box bg-base-200/60 p-2 text-xs">{{ component.body }}</pre>
            </dd>
          </div>
        </dl>
      </section>

      <section class="rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="flex items-center justify-between border-b border-base-300 px-5 py-3">
          <h2 class="text-lg font-semibold">Fetch log</h2>
          <span class="text-xs opacity-60">{{ runs.length }} recent checks</span>
        </div>

        <div v-if="!runs.length" class="p-6 text-center text-sm opacity-70">
          No checks recorded yet. The first one appears after the next run.
        </div>

        <div v-else class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>When</th>
                <th>Result</th>
                <th>HTTP</th>
                <th>Duration</th>
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="run in runs" :key="run.id" class="align-top">
                <td class="whitespace-nowrap text-xs">
                  <LocalTime :at="run.fetchedAt" />
                </td>
                <td>
                  <span class="badge badge-sm" :class="run.ok ? 'badge-success' : 'badge-error'">
                    {{ run.ok ? 'OK' : 'Failed' }}
                  </span>
                </td>
                <td class="text-xs tabular-nums">{{ run.httpStatus ?? '—' }}</td>
                <td class="text-xs tabular-nums">
                  {{ run.durationMs != null ? `${run.durationMs} ms` : '—' }}
                </td>
                <td class="text-xs opacity-70">{{ errorSentence(run.error) || '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>

    <ConfirmDialog
      v-if="removing && component"
      heading="Delete component"
      :message="`${component.name} is removed from this monitor. Its history is kept.`"
      confirm-label="Delete"
      :busy="removeBusy"
      :error="removeError"
      @cancel="removing = false"
      @confirm="remove"
    />
  </div>
</template>
