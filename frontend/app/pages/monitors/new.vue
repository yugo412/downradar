<script setup lang="ts">
import type { AdminService, MonitorFormPayload } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Monitor a website', robots: 'noindex, nofollow' })

const busy = ref(false)
const error = ref('')

async function save(payload: MonitorFormPayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<{ service: AdminService }>('/api/v1/monitors', {
      method: 'POST',
      body: {
        name: payload.name,
        visibility: payload.visibility,
        pollIntervalSeconds: payload.pollIntervalSeconds,
        components: payload.components,
      },
    })
    await navigateTo(`/manage/services/${res.service.slug}?created=monitor`)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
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
            <li>
              <NuxtLink to="/monitors" class="transition-colors hover:text-primary">
                Monitors
              </NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">Monitor a website</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="radio" class="size-5" />
            </span>
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                  Monitor a website
                </h1>
                <span class="badge badge-soft badge-info badge-sm">User monitors</span>
              </div>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                Checks URLs you choose yourself on a schedule and records their status and history.
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <NuxtLink to="/monitors" class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100">
            Back to monitors
          </NuxtLink>
        </div>
      </div>

      <div class="mt-6 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_18rem]">
        <section class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6">
          <MonitorForm
            submit-label="Create monitor"
            :busy="busy"
            :error="error"
            @submit="save"
            @cancel="navigateTo('/monitors')"
          />
        </section>

        <aside class="space-y-4">
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">What gets checked</h2>
            <ul class="mt-3 space-y-2 text-xs leading-relaxed text-base-content/50">
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>A homepage, an API health endpoint, or a page nothing else covers.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>Each URL keeps its own schedule, method and headers.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>A private monitor stays out of the catalogue.</span>
              </li>
            </ul>
          </div>

          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Before you save</h2>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              A monitor needs at least one URL. The first check runs after the next poll tick, so its
              state appears a moment later.
            </p>
          </div>
        </aside>
      </div>
    </div>
  </div>
</template>
