<script setup lang="ts">
import type { AdminProfile, ServiceCreated, ServicePayload } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Add service', robots: 'noindex, nofollow' })

const { canManageServices } = useAuth()

const profiles = ref<AdminProfile[]>([])
const categories = ref<string[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')

onMounted(async () => {
  try {
    const [profileRes, categoryRes] = await Promise.all([
      $fetch<{ profiles: AdminProfile[] }>('/api/v1/profiles'),
      $fetch<{ categories: string[] }>('/api/v1/categories'),
    ])
    profiles.value = profileRes.profiles
    categories.value = categoryRes.categories
  } catch (err) {
    error.value = apiError(err, 'Could not load the form options.')
  } finally {
    loading.value = false
  }
})

async function save(payload: ServicePayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<ServiceCreated>('/api/v1/services', {
      method: 'POST',
      body: payload,
    })
    await navigateTo(`/manage/services?created=${res.slug}`)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <ClientOnly>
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
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
              <li>
                <NuxtLink to="/manage/services" class="transition-colors hover:text-primary">
                  {{ canManageServices ? 'Admin' : 'Your services' }}
                </NuxtLink>
              </li>
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
              <li aria-current="page" class="font-medium text-base-content/70">Add service</li>
            </ul>
          </nav>
        </div>
      </div>

      <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
        <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
          <div class="min-w-0">
            <div class="flex items-center gap-2.5">
              <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
                <AppIcon name="server" class="size-5" />
              </span>
              <div>
                <div class="flex flex-wrap items-center gap-2">
                  <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                    Add service
                  </h1>
                  <span
                    class="badge badge-soft badge-sm"
                    :class="canManageServices ? 'badge-primary' : 'badge-info'"
                  >
                    {{ canManageServices ? 'Admin' : 'Your services' }}
                  </span>
                </div>
                <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                  <template v-if="canManageServices">
                    Add a service to the catalogue. It is published straight away and picked up by
                    the poller on its next pass.
                  </template>
                  <template v-else>
                    Add a service to the catalogue. It is checked against every adapter, and it is
                    published as soon as one can read its page.
                  </template>
                </p>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-2">
            <NuxtLink
              to="/manage/services"
              class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100"
            >
              Back to table
            </NuxtLink>
          </div>
        </div>

        <div class="mt-6 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_18rem]">
          <section class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6">
            <div v-if="loading" class="flex justify-center py-10">
              <span class="loading loading-spinner" />
            </div>
            <ServiceForm
              v-else
              :profiles="profiles"
              :categories="categories"
              :show-visibility="true"
              :can-choose-profile="canManageServices"
              :show-group="canManageServices"
              :can-create-group="canManageServices"
              submit-label="Add service"
              :busy="busy"
              :error="error"
              @submit="save"
              @cancel="navigateTo('/manage/services')"
            />
          </section>

          <aside class="space-y-4">
            <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
              <h2 class="text-sm font-bold tracking-tight">How saving works</h2>
              <ul class="mt-3 space-y-2 text-xs leading-relaxed text-base-content/50">
                <template v-if="canManageServices">
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>The service is published straight away.</span>
                  </li>
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>The poller reads it on its next pass.</span>
                  </li>
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span
                      >Polling defaults to every 15 minutes, with a 5-minute active interval.</span
                    >
                  </li>
                </template>
                <template v-else>
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>A new service is checked against every adapter.</span>
                  </li>
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>It is published once an adapter can read its page.</span>
                  </li>
                  <li class="flex gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>Staff look at it if nothing can read the page yet.</span>
                  </li>
                </template>
              </ul>
            </div>

            <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
              <h2 class="text-sm font-bold tracking-tight">Need the table?</h2>
              <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                Go back to search, filter and edit existing rows.
              </p>
              <NuxtLink
                to="/manage/services"
                class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
              >
                Open service list
                <AppIcon name="chevron-right" class="size-3.5" />
              </NuxtLink>
            </div>
          </aside>
        </div>
      </div>
    </div>
  </ClientOnly>
</template>
