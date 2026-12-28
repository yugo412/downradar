<script setup lang="ts">
import type { HealthcheckCheck, HealthcheckReport, HealthcheckVariable } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'Healthcheck', robots: 'noindex, nofollow' })

type CheckID = HealthcheckCheck['id']

// The three checks the api runs, with the sentence that explains each one
// before it has been tried.
const checks: { id: CheckID; title: string; icon: string; body: string }[] = [
  {
    id: 'smtp',
    title: 'SMTP',
    icon: 'mail',
    body: 'One real message is delivered to your own address. Receiving it proves the connection and the credentials the site sends with.',
  },
  {
    id: 'redis',
    title: 'Redis',
    icon: 'database',
    body: 'The api keeps shared state here, so it has to answer a ping. Without it, consecutive poll failures are counted in memory.',
  },
  {
    id: 'env',
    title: 'Environment',
    icon: 'key',
    body: 'Which variables this deployment sets. Only the name and whether a value is there are read, never the value itself.',
  },
]

const report = ref<HealthcheckReport | null>(null)
const running = ref(false)
const error = ref('')

const passed = computed(() => report.value?.checks.filter((c) => c.state === 'pass').length ?? 0)
const setCount = computed(() => report.value?.variables.filter((v) => v.set).length ?? 0)

// The api sends one flat list in the order it wants shown; grouping it here keeps
// the page from asking for the same list a second time.
const envGroups = computed(() => {
  const groups: { name: string; variables: HealthcheckVariable[] }[] = []
  for (const variable of report.value?.variables ?? []) {
    let group = groups.find((g) => g.name === variable.group)
    if (!group) {
      group = { name: variable.group, variables: [] }
      groups.push(group)
    }
    group.variables.push(variable)
  }
  return groups
})

function result(id: CheckID): HealthcheckCheck | null {
  return report.value?.checks.find((c) => c.id === id) ?? null
}

function badgeClass(check: HealthcheckCheck | null): string {
  if (check?.state === 'pass') return 'badge-success'
  if (check?.state === 'fail') return 'badge-error'
  return 'text-base-content/50'
}

function badgeLabel(check: HealthcheckCheck | null): string {
  if (check?.state === 'pass') return 'Pass'
  if (check?.state === 'fail') return 'Fail'
  return 'Not run'
}

async function run() {
  if (running.value) return

  running.value = true
  error.value = ''

  try {
    report.value = await $fetch<HealthcheckReport>('/api/v1/staff/healthcheck', {
      method: 'POST',
    })
  } catch (err) {
    error.value = apiError(err, 'Could not run the checks.')
  } finally {
    running.value = false
  }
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
            <li class="text-base-content/45">Tools</li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">Healthcheck</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="activity" class="size-5" />
            </span>
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                  Healthcheck
                </h1>
                <span class="badge badge-soft badge-primary badge-sm">Staff</span>
              </div>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                Live checks for what the site depends on. Running them sends one real test email to
                your account address, so it only happens when you press the button.
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <button
            type="button"
            class="btn btn-primary btn-sm h-10 gap-1.5 px-4"
            :disabled="running"
            @click="run"
          >
            <span v-if="running" class="loading loading-spinner loading-sm" />
            <AppIcon v-else name="refresh" class="size-3.5" />
            {{ report ? 'Run again' : 'Run checks' }}
          </button>
        </div>
      </div>

      <AlertBox v-if="error" tone="error" title="Could not run the checks" class="mt-5">
        {{ error }}
      </AlertBox>

      <p v-if="report" class="mt-5 text-xs text-base-content/45" aria-live="polite">
        Last run <LocalTime :at="report.ranAt" />. {{ passed }} of
        {{ report.checks.length }} checks passed.
      </p>

      <div class="mt-6 grid items-start gap-5 sm:grid-cols-2 lg:grid-cols-3">
        <section
          v-for="c in checks"
          :key="c.id"
          class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm"
          :aria-labelledby="`check-${c.id}`"
        >
          <div class="flex items-start justify-between gap-3">
            <div class="flex items-center gap-2.5">
              <span class="grid size-9 place-items-center rounded-xl bg-primary/10 text-primary">
                <AppIcon :name="c.icon" class="size-4" />
              </span>
              <h2 :id="`check-${c.id}`" class="text-sm font-bold tracking-tight">
                {{ c.title }}
              </h2>
            </div>
            <span class="badge badge-soft badge-sm" :class="badgeClass(result(c.id))">
              {{ badgeLabel(result(c.id)) }}
            </span>
          </div>

          <p
            v-if="result(c.id)"
            class="mt-3 text-sm leading-relaxed break-words"
            :class="result(c.id)?.state === 'fail' ? 'text-error' : 'text-base-content/70'"
          >
            {{ result(c.id)?.detail }}
          </p>
          <p v-else class="mt-3 text-sm leading-relaxed text-base-content/50">{{ c.body }}</p>
        </section>
      </div>

      <section
        v-if="report"
        class="mt-5 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
        aria-labelledby="env-vars-title"
      >
        <div
          class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
        >
          <div class="min-w-0">
            <h2 id="env-vars-title" class="text-sm font-bold tracking-tight">
              Environment variables
            </h2>
            <p class="mt-0.5 text-[11px] text-base-content/45">
              Names only. The api never sends a value to this page.
            </p>
          </div>
          <p class="text-xs font-medium text-base-content/45">
            {{ setCount }} set, {{ report.variables.length - setCount }} missing
          </p>
        </div>

        <div class="grid gap-x-8 gap-y-6 p-4 sm:grid-cols-2 sm:p-5">
          <div v-for="group in envGroups" :key="group.name">
            <h3 class="text-[10px] font-bold tracking-[0.12em] text-base-content/35 uppercase">
              {{ group.name }}
            </h3>
            <ul class="mt-2 divide-y divide-base-300/55">
              <li
                v-for="v in group.variables"
                :key="v.name"
                class="flex items-center justify-between gap-3 py-2"
              >
                <span class="flex min-w-0 flex-wrap items-center gap-2">
                  <code class="font-mono text-[11px] text-base-content/65">{{ v.name }}</code>
                  <span v-if="v.required" class="badge badge-soft badge-xs text-base-content/45">
                    required
                  </span>
                </span>
                <span
                  class="badge badge-soft badge-xs"
                  :class="v.set ? 'badge-success' : v.required ? 'badge-error' : 'text-base-content/50'"
                >
                  {{ v.set ? 'Set' : 'Missing' }}
                </span>
              </li>
            </ul>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>
