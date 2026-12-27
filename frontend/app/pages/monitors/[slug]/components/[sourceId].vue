<script setup lang="ts">
import type { ComponentConfigDraft, MonitorComponentDetail, PollRun } from '~/types/api'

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
  <div>
    <div class="border-b border-base-300/70 bg-base-100/65">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav
          class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45"
          aria-label="Breadcrumb"
        >
          <ul class="flex items-center gap-1 whitespace-nowrap">
            <li>
              <NuxtLink
                to="/"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="activity" class="size-3.5" />Overview
              </NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li>
              <NuxtLink to="/monitors" class="transition-colors hover:text-primary"
                >Monitors</NuxtLink
              >
            </li>
            <template v-if="component">
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
              <li>
                <NuxtLink
                  :to="`/manage/services/${slug}`"
                  class="transition-colors hover:text-primary"
                >
                  {{ component.monitorName }}
                </NuxtLink>
              </li>
            </template>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">
              {{ component?.name ?? 'Component' }}
            </li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div v-if="loading" class="flex justify-center py-16">
        <span class="loading loading-spinner" />
      </div>

      <AlertBox v-else-if="error" tone="error" title="Could not load this component">
        {{ error }}
      </AlertBox>

      <template v-else-if="component">
        <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
          <div class="min-w-0">
            <div class="flex items-start gap-2.5">
              <span
                class="grid size-10 shrink-0 place-items-center rounded-xl bg-primary/10 text-primary"
              >
                <AppIcon name="radio" class="size-5" />
              </span>
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                    {{ component.name }}
                  </h1>
                  <StatusBadge v-if="component.status" :status="component.status" size="sm" />
                  <span
                    v-if="component.monitorPaused"
                    class="badge badge-soft badge-warning badge-sm"
                  >
                    Checks paused
                  </span>
                </div>
                <a
                  :href="component.url"
                  target="_blank"
                  rel="noreferrer"
                  class="mt-1 inline-flex max-w-full items-center gap-1 text-sm break-all text-primary hover:underline"
                >
                  {{ component.url }}
                  <AppIcon name="external" class="size-3.5 shrink-0" />
                </a>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-2">
            <button
              type="button"
              class="btn btn-outline btn-sm h-10 gap-1.5 border-base-300 bg-base-100"
              @click="openEdit"
            >
              <AppIcon name="pencil" class="size-3.5" />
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
        </div>

        <AlertBox
          v-if="actionError"
          tone="error"
          title="Could not change this component"
          class="mt-5"
        >
          {{ actionError }}
        </AlertBox>

        <section
          v-if="editing"
          class="mt-6 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6"
          aria-labelledby="component-edit-title"
        >
          <div class="flex items-start justify-between gap-3">
            <div>
              <h2 id="component-edit-title" class="text-sm font-bold tracking-tight">
                Edit component
              </h2>
              <p class="mt-1 text-xs text-base-content/45">
                The URL, how it is requested, and how often it is checked.
              </p>
            </div>
            <button
              type="button"
              class="btn btn-text btn-xs btn-circle h-7 w-7 text-base-content/40"
              aria-label="Close the editor"
              @click="editing = false"
            >
              <AppIcon name="x" class="size-4" />
            </button>
          </div>

          <div class="mt-4 grid gap-3 sm:grid-cols-2">
            <label class="block text-xs font-semibold text-base-content/65">
              Name
              <input
                v-model="editName"
                type="text"
                class="input mt-1.5 h-10 w-full text-sm"
                maxlength="80"
              />
            </label>
            <label class="block text-xs font-semibold text-base-content/65">
              URL
              <input
                v-model="editUrl"
                type="url"
                class="input mt-1.5 h-10 w-full font-mono text-sm"
                maxlength="2048"
              />
            </label>
          </div>

          <MonitorRequestFields class="mt-3" :config="editConfig" :has-auth="component.hasAuth" />

          <p v-if="saveError" role="alert" class="mt-3 field-error">{{ saveError }}</p>

          <div class="mt-4 flex flex-wrap items-center gap-2 border-t border-base-300/70 pt-4">
            <button
              type="button"
              class="btn btn-primary btn-sm h-9 gap-1.5"
              :disabled="saving"
              @click="save"
            >
              <span v-if="saving" class="loading loading-spinner loading-xs" />
              <AppIcon v-else name="check" class="size-3.5" />
              Save changes
            </button>
            <button
              type="button"
              class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
              :disabled="saving"
              @click="editing = false"
            >
              Cancel
            </button>
          </div>
        </section>

        <section
          class="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-4"
          aria-label="Component summary"
        >
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
              Total requests
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight tabular-nums">
              {{ component.stats.total }}
            </p>
          </div>
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
              Succeeded
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight tabular-nums text-success">
              {{ component.stats.succeeded }}
            </p>
          </div>
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
              Failed
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight tabular-nums text-error">
              {{ component.stats.failed }}
            </p>
          </div>
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
              Last duration
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight tabular-nums">
              <template v-if="component.stats.lastDurationMs != null">
                {{ component.stats.lastDurationMs }} ms
              </template>
              <template v-else
                ><span class="text-base font-medium text-base-content/40">none</span></template
              >
            </p>
          </div>
        </section>

        <section
          class="mt-4 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm"
          aria-labelledby="component-config-title"
        >
          <h2 id="component-config-title" class="text-sm font-bold tracking-tight">
            Configuration
          </h2>
          <dl class="mt-4 grid gap-x-6 gap-y-4 text-sm sm:grid-cols-2 lg:grid-cols-4">
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Method
              </dt>
              <dd class="mt-0.5 font-mono text-xs">{{ component.method || 'GET' }}</dd>
            </div>
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Interval
              </dt>
              <dd class="mt-0.5 text-xs text-base-content/70">{{ intervalLabel(component) }}</dd>
            </div>
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Timeout
              </dt>
              <dd class="mt-0.5 text-xs text-base-content/70">{{ component.timeoutMs }} ms</dd>
            </div>
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Auth
              </dt>
              <dd class="mt-0.5 text-xs text-base-content/70">{{ authLabel(component) }}</dd>
            </div>
            <div class="sm:col-span-2">
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Headers
              </dt>
              <dd class="mt-0.5 font-mono text-[11px] text-base-content/60">
                {{ component.headers?.length ? component.headers.join(', ') : 'None' }}
              </dd>
            </div>
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Next check
              </dt>
              <dd class="mt-0.5 text-xs text-base-content/70">
                <LocalTime v-if="component.nextCheckAt" :at="component.nextCheckAt" />
                <span v-else class="text-base-content/40">Not scheduled</span>
              </dd>
            </div>
            <div>
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Last check
              </dt>
              <dd class="mt-0.5 text-xs text-base-content/70">
                <LocalTime
                  v-if="component.stats.lastCheckedAt || component.lastCheckedAt"
                  :at="component.stats.lastCheckedAt || component.lastCheckedAt!"
                />
                <span v-else class="text-base-content/40">Never</span>
              </dd>
            </div>
            <div v-if="component.hasBody" class="sm:col-span-2 lg:col-span-4">
              <dt class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Body
              </dt>
              <dd class="mt-1">
                <span class="badge badge-soft badge-secondary badge-xs">{{ component.bodyType }}</span>
                <pre class="mt-1.5 overflow-x-auto rounded-lg bg-base-200/60 p-2.5 text-[11px]">{{
                  component.body
                }}</pre>
              </dd>
            </div>
          </dl>
        </section>

        <section
          class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
          aria-labelledby="component-log-title"
        >
          <div
            class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
          >
            <div class="min-w-0">
              <h2 id="component-log-title" class="text-sm font-bold tracking-tight">Fetch log</h2>
              <p class="mt-0.5 text-[11px] text-base-content/45">
                Every check this component answered, newest first.
              </p>
            </div>
            <p class="text-xs font-medium text-base-content/45">
              {{ runs.length }} recent {{ runs.length === 1 ? 'check' : 'checks' }}
            </p>
          </div>

          <div v-if="!runs.length" class="px-6 py-12 text-center text-sm text-base-content/45">
            No checks recorded yet. The first one appears after the next run.
          </div>

          <div v-else class="overflow-x-auto">
            <table class="admin-table no-sticky w-full text-left">
              <thead>
                <tr>
                  <th scope="col" class="min-w-[9rem]">When</th>
                  <th scope="col" class="min-w-[7rem]">Result</th>
                  <th scope="col" class="min-w-[5rem]">HTTP</th>
                  <th scope="col" class="min-w-[6rem]">Duration</th>
                  <th scope="col" class="min-w-[10rem]">Error</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-base-300/55">
                <tr v-for="run in runs" :key="run.id" class="align-top">
                  <td class="whitespace-nowrap text-xs text-base-content/60">
                    <LocalTime :at="run.fetchedAt" />
                  </td>
                  <td>
                    <span
                      class="badge badge-soft badge-xs gap-1"
                      :class="run.ok ? 'badge-success' : 'badge-error'"
                    >
                      <span class="badge-dot" />{{ run.ok ? 'OK' : 'Failed' }}
                    </span>
                  </td>
                  <td class="text-xs tabular-nums text-base-content/60">
                    {{ run.httpStatus ?? 'none' }}
                  </td>
                  <td class="text-xs tabular-nums text-base-content/60">
                    {{ run.durationMs != null ? `${run.durationMs} ms` : 'none' }}
                  </td>
                  <td class="text-xs text-base-content/60">
                    {{ errorSentence(run.error) || 'none' }}
                  </td>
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
  </div>
</template>
