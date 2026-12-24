<script setup lang="ts">
import type { GroupPayload } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'New group', robots: 'noindex, nofollow' })

const busy = ref(false)
const error = ref('')

async function save(payload: GroupPayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<{ slug: string }>('/api/v1/staff/groups', {
      method: 'POST',
      body: payload,
    })
    await navigateTo(`/groups/${res.slug}`)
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
              <NuxtLink to="/groups" class="transition-colors hover:text-primary">Groups</NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">New group</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="layers" class="size-5" />
            </span>
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                  New group
                </h1>
                <span class="badge badge-soft badge-primary badge-sm">Staff</span>
              </div>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                The address is made from the name. Services are put in the group from their edit
                form.
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <NuxtLink to="/groups" class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100">
            Back to groups
          </NuxtLink>
        </div>
      </div>

      <div class="mt-6 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_18rem]">
        <section class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6">
          <GroupForm
            submit-label="Create group"
            :busy="busy"
            :error="error"
            @submit="save"
            @cancel="navigateTo('/groups')"
          />
        </section>

        <aside class="space-y-4">
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">What a group does</h2>
            <ul class="mt-3 space-y-2 text-xs leading-relaxed text-base-content/50">
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>It collects services from one vendor on one page.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>A service belongs to one group at a time.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>Its page is public once it holds a published service.</span>
              </li>
            </ul>
          </div>

          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Need the table?</h2>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              Groups can also be created while editing a service, from its form.
            </p>
            <NuxtLink
              to="/manage/services"
              class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
            >
              Open admin table
              <AppIcon name="chevron-right" class="size-3.5" />
            </NuxtLink>
          </div>
        </aside>
      </div>
    </div>
  </div>
</template>
