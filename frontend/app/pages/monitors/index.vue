<script setup lang="ts">
import type { AdminService, MonitorComponent } from '~/types/api'

definePageMeta({ ssr: false })

useSeoMeta({
  title: 'Monitors',
  description: 'Self-monitored websites checked on a schedule.',
  robots: 'noindex, nofollow',
})

const { user, loaded, canManageServices, isAdmin } = useAuth()
const { format: formatLocal } = useLocalTime()

const search = ref('')
const showRemoved = ref(false)
const expandedChecks = ref(new Set<string>())

function toggleCheckList(slug: string) {
  const next = new Set(expandedChecks.value)
  if (next.has(slug)) next.delete(slug)
  else next.add(slug)
  expandedChecks.value = next
}

const adminRows = ref<AdminService[]>([])
const pending = ref(true)
const error = ref(false)

// A guest has nothing to read. A signed in person asks for the rows they may
// manage: their own, or every monitor for staff. The public catalogue belongs
// to the home page.
async function load() {
  if (!user.value) {
    adminRows.value = []
    error.value = false
    pending.value = false
    return
  }

  pending.value = true
  error.value = false
  try {
    const res = await $fetch<{ services: AdminService[] }>('/api/v1/services?filter=all')
    adminRows.value = res.services
  } catch {
    error.value = true
  } finally {
    pending.value = false
  }
}

watch(
  [loaded, user],
  () => {
    if (loaded.value) void load()
  },
  { immediate: true },
)

async function refresh() {
  await load()
}

// Staff look after every monitor, so their list is the whole set. A subscriber
// only ever sees the monitors they own.
const allMonitors = computed(() => {
  const monitors = adminRows.value.filter((service) => service.kind === 'monitor')
  if (canManageServices.value) return monitors
  return monitors.filter((service) => service.ownerId === user.value?.id)
})

// A subscriber cannot restore a removed monitor, so it leaves their list once
// it is off the site. Staff still see it and can restore or purge it.
const scopedMonitors = computed(() => {
  if (!canManageServices.value) return allMonitors.value.filter((service) => service.active)
  if (showRemoved.value) return allMonitors.value
  return allMonitors.value.filter((service) => service.active)
})

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  if (!needle) return scopedMonitors.value
  return scopedMonitors.value.filter(
    (service) =>
      service.name.toLowerCase().includes(needle) ||
      (service.region ?? '').toLowerCase().includes(needle) ||
      service.slug.toLowerCase().includes(needle) ||
      service.url.toLowerCase().includes(needle),
  )
})

const editing = ref<AdminService | null>(null)
const removing = ref<AdminService | null>(null)
const removeBusy = ref(false)
const removeError = ref('')
const removingComponent = ref<{ monitor: AdminService; component: MonitorComponent } | null>(null)
const removeComponentBusy = ref(false)
const removeComponentError = ref('')
const purging = ref<AdminService | null>(null)
const purgeBusy = ref(false)
const purgeError = ref('')
const actionError = ref('')
const actionNotice = ref('')
const pausing = ref('')
const pinBusy = ref('')

function ownsMonitor(monitor: AdminService) {
  return Boolean(monitor.ownerId && monitor.ownerId === user.value?.id)
}

function canRemove(monitor: AdminService) {
  return ownsMonitor(monitor) || canManageServices.value
}

function canPurge(monitor: AdminService) {
  return !monitor.active && isAdmin.value
}

function canPin(monitor: AdminService) {
  return (
    isAdmin.value &&
    monitor.active &&
    monitor.status === 'published' &&
    monitor.visibility === 'public'
  )
}

function removalMessage(monitor: AdminService | null) {
  if (!monitor) return ''
  return `${serviceDisplayName(monitor)} is taken off the site and stops being checked. Its history is kept.`
}

function purgeMessage(monitor: AdminService | null) {
  if (!monitor) return ''
  return `${serviceDisplayName(monitor)} is deleted for good, along with its components, status events, poll runs and every alert pointing at it, including alerts that belong to other people. Nothing brings it back.`
}

async function confirmRemove() {
  if (!removing.value) return
  removeBusy.value = true
  removeError.value = ''
  try {
    await $fetch(`/api/v1/services/${removing.value.slug}`, { method: 'DELETE' })
    actionNotice.value = `${serviceDisplayName(removing.value)} is taken off the site.`
    removing.value = null
    await refresh()
  } catch (err) {
    removeError.value = apiError(err)
  } finally {
    removeBusy.value = false
  }
}

function editComponent(monitor: AdminService, component: MonitorComponent) {
  return `/monitors/${monitor.slug}/components/${component.sourceId}?edit=1`
}

function viewComponent(monitor: AdminService, component: MonitorComponent) {
  return `/monitors/${monitor.slug}/components/${component.sourceId}`
}

async function confirmRemoveComponent() {
  if (!removingComponent.value) return
  removeComponentBusy.value = true
  removeComponentError.value = ''

  try {
    await $fetch(
      `/api/v1/monitors/${removingComponent.value.monitor.slug}/components/${removingComponent.value.component.sourceId}`,
      { method: 'DELETE' },
    )
    removingComponent.value = null
    await refresh()
  } catch (err) {
    removeComponentError.value = apiError(err)
  } finally {
    removeComponentBusy.value = false
  }
}

async function confirmPurge() {
  if (!purging.value) return
  purgeBusy.value = true
  purgeError.value = ''
  try {
    const name = serviceDisplayName(purging.value)
    await $fetch(`/api/v1/services/${purging.value.slug}?force=true`, { method: 'DELETE' })
    purging.value = null
    actionError.value = ''
    actionNotice.value = `${name} and its history are gone for good.`
    await refresh()
  } catch (err) {
    purgeError.value = apiError(err)
  } finally {
    purgeBusy.value = false
  }
}

async function restore(monitor: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  try {
    await $fetch(`/api/v1/services/${monitor.slug}`, {
      method: 'PATCH',
      body: { active: true },
    })
    actionNotice.value = `${serviceDisplayName(monitor)} is restored and will be checked again.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
  }
}

async function togglePin(monitor: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  pinBusy.value = monitor.slug
  try {
    const res = await $fetch<{ pinned: boolean }>(`/api/v1/services/${monitor.slug}/pin`, {
      method: 'POST',
      body: { pinned: !monitor.pinned },
    })
    actionNotice.value = res.pinned
      ? `${serviceDisplayName(monitor)} is pinned to the top of the board.`
      : `${serviceDisplayName(monitor)} is no longer pinned.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
  } finally {
    pinBusy.value = ''
  }
}

async function toggleChecks(monitor: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  pausing.value = monitor.slug
  try {
    await $fetch(`/api/v1/services/${monitor.slug}`, {
      method: 'PATCH',
      body: { paused: !monitor.paused },
    })
    actionNotice.value = monitor.paused
      ? `${serviceDisplayName(monitor)} is being checked again.`
      : `${serviceDisplayName(monitor)} is paused. Checks stop and the last known state is kept.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err, 'Could not change checks.')
  } finally {
    pausing.value = ''
  }
}

async function onChanged() {
  editing.value = null
  await refresh()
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
              <li aria-current="page" class="font-medium text-base-content/70">Monitors</li>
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
                    Monitors
                  </h1>
                  <span class="badge badge-soft badge-info badge-sm">User monitors</span>
                </div>
                <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                  <template v-if="!user">
                    Not every site publishes a status page. Sign in to check your own URLs on a
                    schedule.
                  </template>
                  <template v-else-if="canManageServices">
                    Self-monitored websites from every account, with the URLs they check and their
                    schedule.
                  </template>
                  <template v-else>
                    Websites you check yourself. Each URL is checked on its schedule and keeps its
                    history.
                  </template>
                </p>
              </div>
            </div>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-2">
            <NuxtLink
              v-if="user"
              to="/monitors/new"
              class="btn btn-primary btn-sm h-10 gap-1.5 px-4"
            >
              <AppIcon name="plus" class="size-4" />
              Monitor a website
            </NuxtLink>
          </div>
        </div>

        <AlertBox
          v-if="user && actionNotice"
          tone="success"
          role="status"
          title="Monitor updated"
          class="mt-5"
        >
          {{ actionNotice }}
        </AlertBox>
        <AlertBox
          v-if="user && actionError"
          tone="error"
          title="Could not change this monitor"
          class="mt-5"
        >
          {{ actionError }}
        </AlertBox>

        <AlertBox v-if="error" tone="error" title="Could not load the monitors" class="mt-5">
          Try again in a moment.
        </AlertBox>

        <div v-else-if="pending" class="flex justify-center py-16">
          <span class="loading loading-spinner" />
        </div>

        <MonitorIntro v-else-if="!user" class="mt-6" />
        <MonitorIntro v-else-if="!allMonitors.length" signed-in class="mt-6" />

        <template v-else>
          <section
            class="mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm"
            aria-label="Monitor filters"
          >
            <div
              class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between sm:p-4"
            >
              <label class="relative block min-w-0 flex-1">
                <span
                  class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35"
                >
                  <AppIcon name="search" class="size-4" />
                </span>
                <input
                  v-model="search"
                  type="search"
                  class="input h-10 w-full pl-9 text-sm"
                  placeholder="Search by name, slug, or url"
                  aria-label="Search monitors"
                  autocomplete="off"
                />
              </label>
              <div class="flex flex-wrap items-center gap-3">
                <label
                  v-if="canManageServices"
                  class="flex cursor-pointer items-center gap-2 text-xs font-medium text-base-content/60"
                >
                  <input
                    v-model="showRemoved"
                    type="checkbox"
                    class="checkbox checkbox-sm checkbox-primary"
                  />
                  Show removed
                </label>
              </div>
            </div>
          </section>

          <section
            class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
            aria-labelledby="monitors-table-title"
          >
            <div
              class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
            >
              <div class="min-w-0">
                <h2 id="monitors-table-title" class="text-sm font-bold tracking-tight">
                  Monitor list
                </h2>
                <p class="mt-0.5 text-[11px] text-base-content/45">
                  Each URL is checked on its own schedule.
                </p>
              </div>
              <p class="text-xs font-medium text-base-content/45" aria-live="polite">
                Showing {{ filtered.length }} of {{ allMonitors.length }} monitors
              </p>
            </div>

            <div v-if="filtered.length" class="hidden overflow-x-auto md:block">
              <table class="admin-table w-full text-left">
                <thead>
                  <tr>
                    <th scope="col" class="min-w-[14rem]">Monitor</th>
                    <th v-if="isAdmin" scope="col" class="min-w-[8rem]">User</th>
                    <th scope="col" class="min-w-[10rem]">Status</th>
                    <th scope="col" class="min-w-[8rem]">Schedule</th>
                    <th scope="col" class="min-w-[6rem]">Updated</th>
                    <th scope="col" class="w-[7.5rem] text-right">Actions</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-base-300/55">
                  <template v-for="m in filtered" :key="m.slug">
                    <tr class="align-top">
                      <td>
                        <div class="min-w-0">
                          <NuxtLink
                            :to="`/manage/services/${m.slug}`"
                            class="font-semibold leading-snug text-base-content hover:text-primary"
                          >
                            {{ serviceDisplayName(m) }}
                          </NuxtLink>
                          <p class="mt-0.5 truncate font-mono text-[11px] text-base-content/40">
                            /{{ m.slug }}
                          </p>
                          <div v-if="m.pinned" class="mt-1 flex flex-wrap items-center gap-1">
                            <span class="badge badge-primary badge-xs gap-1">
                              <AppIcon name="pin" class="size-2.5" />
                              Pinned
                            </span>
                          </div>
                          <p class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-base-content/50">
                            <span>{{ monitorAlertLine(m.alert) }}</span>
                            <template v-if="ownsMonitor(m) || !canManageServices">
                              <span class="text-base-content/25">&middot;</span>
                              <NuxtLink
                                :to="`/alerts/${m.slug}`"
                                class="font-semibold text-primary hover:underline"
                              >
                                {{ m.alert?.state && m.alert.state !== 'none' ? 'Manage' : 'Get alerts' }}
                              </NuxtLink>
                            </template>
                          </p>
                        </div>
                      </td>
                      <td v-if="isAdmin" class="text-xs text-base-content/60" :title="m.ownerEmail">
                        {{ m.ownerName || 'unknown' }}
                      </td>
                      <td>
                        <div class="flex flex-wrap items-center gap-1.5">
                          <StatusBadge v-if="m.active" :status="m.state" size="sm" />
                          <span v-else class="badge badge-soft badge-secondary badge-sm"
                            >removed</span
                          >
                          <span
                            v-if="m.visibility === 'private'"
                            class="badge badge-soft badge-secondary badge-xs"
                            title="Only you and the staff can see it"
                            >Private</span
                          >
                          <span
                            v-if="m.paused"
                            class="badge badge-soft badge-warning badge-xs"
                            title="Checks are paused; the last known state is kept"
                            >Paused</span
                          >
                        </div>
                      </td>
                      <td>
                        <div class="text-xs text-base-content/60">
                          {{ monitorIntervalLabel(m.pollIntervalSeconds) }}
                        </div>
                        <button
                          type="button"
                          class="mt-0.5 inline-flex items-center gap-1 text-[11px] font-semibold text-primary hover:underline"
                          :aria-expanded="expandedChecks.has(m.slug)"
                          @click="toggleCheckList(m.slug)"
                        >
                          {{ monitorCheckCount(m.components) }}
                          <AppIcon
                            name="chevron-down"
                            class="size-3 transition-transform"
                            :class="expandedChecks.has(m.slug) ? 'rotate-180' : ''"
                          />
                        </button>
                      </td>
                      <td
                        class="whitespace-nowrap text-xs text-base-content/55"
                        :title="formatLocal(m.updatedAt)"
                      >
                        <LiveAgo :at="m.updatedAt" />
                      </td>
                      <td>
                        <div class="flex items-center justify-end whitespace-nowrap">
                          <ServiceActions
                            :service="m"
                            :can-edit="canManageServices || ownsMonitor(m)"
                            :can-manage="canManageServices"
                            :can-remove="canRemove(m)"
                            :can-purge="canPurge(m)"
                            :retrying="false"
                            :pausing="pausing === m.slug"
                            :can-pin="canPin(m)"
                            :pinning="pinBusy === m.slug"
                            @edit="editing = m"
                            @pin="togglePin(m)"
                            @pause="toggleChecks(m)"
                            @restore="restore(m)"
                            @remove="removing = m"
                            @purge="purging = m"
                          />
                        </div>
                      </td>
                    </tr>
                    <tr v-if="expandedChecks.has(m.slug)">
                      <td :colspan="isAdmin ? 6 : 5" class="bg-base-200/30 p-3">
                        <div class="overflow-hidden rounded-xl border border-base-300 bg-base-100">
                          <table class="admin-table no-sticky w-full text-left">
                            <thead>
                              <tr>
                                <th scope="col" class="min-w-[10rem]">Component</th>
                                <th scope="col" class="min-w-[12rem]">Check URL</th>
                                <th scope="col" class="w-[7rem] text-right">Actions</th>
                              </tr>
                            </thead>
                            <tbody class="divide-y divide-base-300/55">
                              <tr v-for="c in m.monitorComponents" :key="c.sourceId">
                                <td>
                                  <NuxtLink
                                    :to="viewComponent(m, c)"
                                    class="text-xs font-semibold text-base-content hover:text-primary"
                                  >
                                    {{ c.name }}
                                  </NuxtLink>
                                </td>
                                <td>
                                  <a
                                    :href="c.url"
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    class="break-all font-mono text-[11px] text-primary hover:underline"
                                  >
                                    {{ c.url }}
                                  </a>
                                </td>
                                <td>
                                  <div
                                    class="flex items-center justify-end gap-0.5 whitespace-nowrap"
                                  >
                                    <NuxtLink
                                      :to="editComponent(m, c)"
                                      class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/60 hover:text-primary"
                                    >
                                      Edit
                                    </NuxtLink>
                                    <ComponentMenu
                                      :name="c.name"
                                      :paused="m.paused"
                                      :busy="pausing === m.slug"
                                      @pause="toggleChecks(m)"
                                      @remove="removingComponent = { monitor: m, component: c }"
                                    />
                                  </div>
                                </td>
                              </tr>
                              <tr v-if="!m.monitorComponents.length">
                                <td colspan="3" class="text-xs text-base-content/45">No checks.</td>
                              </tr>
                            </tbody>
                          </table>
                        </div>
                      </td>
                    </tr>
                  </template>
                </tbody>
              </table>
            </div>

            <ul v-if="filtered.length" class="flex flex-col gap-3 p-3 md:hidden">
              <li
                v-for="m in filtered"
                :key="m.slug"
                class="rounded-xl border border-base-300 bg-base-100 p-4 shadow-sm"
              >
                <div class="flex items-start justify-between gap-3">
                  <div class="min-w-0">
                    <NuxtLink
                      :to="`/manage/services/${m.slug}`"
                      class="font-semibold leading-snug text-base-content hover:text-primary"
                    >
                      {{ serviceDisplayName(m) }}
                    </NuxtLink>
                    <p class="mt-0.5 truncate font-mono text-[11px] text-base-content/40">
                      /{{ m.slug }}
                    </p>
                  </div>
                  <div class="flex shrink-0 flex-wrap items-center justify-end gap-1">
                    <StatusBadge v-if="m.active" :status="m.state" size="sm" />
                    <span v-else class="badge badge-soft badge-secondary badge-sm">removed</span>
                    <span
                      v-if="m.visibility === 'private'"
                      class="badge badge-soft badge-secondary badge-xs"
                      title="Only you and the staff can see it"
                      >Private</span
                    >
                    <span
                      v-if="m.paused"
                      class="badge badge-soft badge-warning badge-xs"
                      title="Checks are paused; the last known state is kept"
                      >Paused</span
                    >
                  </div>
                </div>

                <div class="mt-2 flex flex-wrap items-center gap-2 text-xs text-base-content/55">
                  <span>{{ monitorIntervalLabel(m.pollIntervalSeconds) }}</span>
                  <span class="size-1 rounded-full bg-base-content/20" />
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 font-semibold text-primary hover:underline"
                    :aria-expanded="expandedChecks.has(m.slug)"
                    @click="toggleCheckList(m.slug)"
                  >
                    {{ monitorCheckCount(m.components) }}
                    <AppIcon
                      name="chevron-down"
                      class="size-3 transition-transform"
                      :class="expandedChecks.has(m.slug) ? 'rotate-180' : ''"
                    />
                  </button>
                </div>

                <div class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-base-content/50">
                  <span>{{ monitorAlertLine(m.alert) }}</span>
                  <template v-if="ownsMonitor(m) || !canManageServices">
                    <span class="text-base-content/25">&middot;</span>
                    <NuxtLink
                      :to="`/alerts/${m.slug}`"
                      class="font-semibold text-primary hover:underline"
                    >
                      {{ m.alert?.state && m.alert.state !== 'none' ? 'Manage' : 'Get alerts' }}
                    </NuxtLink>
                  </template>
                </div>

                <ul
                  v-if="expandedChecks.has(m.slug)"
                  class="mt-2 divide-y divide-base-300/60 rounded-xl border border-base-300"
                >
                  <li
                    v-for="c in m.monitorComponents"
                    :key="c.sourceId"
                    class="flex flex-col gap-1 p-3"
                  >
                    <NuxtLink
                      :to="viewComponent(m, c)"
                      class="text-xs font-semibold text-base-content hover:text-primary"
                    >
                      {{ c.name }}
                    </NuxtLink>
                    <a
                      :href="c.url"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="break-all font-mono text-[11px] text-primary hover:underline"
                    >
                      {{ c.url }}
                    </a>
                    <div class="mt-1 flex items-center justify-end gap-0.5">
                      <NuxtLink
                        :to="editComponent(m, c)"
                        class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/60 hover:text-primary"
                      >
                        Edit
                      </NuxtLink>
                      <ComponentMenu
                        :name="c.name"
                        :paused="m.paused"
                        :busy="pausing === m.slug"
                        @pause="toggleChecks(m)"
                        @remove="removingComponent = { monitor: m, component: c }"
                      />
                    </div>
                  </li>
                  <li v-if="!m.monitorComponents.length" class="p-3 text-xs text-base-content/45">
                    No checks.
                  </li>
                </ul>

                <div
                  class="mt-2 text-[11px] text-base-content/40"
                  :title="formatLocal(m.updatedAt)"
                >
                  updated <LiveAgo :at="m.updatedAt" />
                </div>

                <div v-if="m.pinned" class="mt-1 flex flex-wrap items-center gap-1">
                  <span class="badge badge-primary badge-xs gap-1">
                    <AppIcon name="pin" class="size-2.5" />
                    Pinned
                  </span>
                </div>

                <div v-if="m.ownerId && isAdmin" class="mt-1">
                  <span class="badge badge-soft badge-secondary badge-xs" :title="m.ownerEmail">
                    added by {{ m.ownerName }}
                  </span>
                </div>

                <div class="mt-3">
                  <ServiceActions
                    :service="m"
                    :can-edit="canManageServices || ownsMonitor(m)"
                    :can-manage="canManageServices"
                    :can-remove="canRemove(m)"
                    :can-purge="canPurge(m)"
                    :retrying="false"
                    :pausing="pausing === m.slug"
                    :can-pin="canPin(m)"
                    :pinning="pinBusy === m.slug"
                    @edit="editing = m"
                    @pin="togglePin(m)"
                    @pause="toggleChecks(m)"
                    @restore="restore(m)"
                    @remove="removing = m"
                    @purge="purging = m"
                  />
                </div>
              </li>
            </ul>

            <div v-if="!filtered.length" class="px-6 py-16 text-center">
              <span
                class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
              >
                <AppIcon name="search" class="size-6" />
              </span>
              <h3 class="mt-4 text-base font-bold tracking-tight">
                <template v-if="search">No monitors match “{{ search }}”</template>
                <template v-else-if="showRemoved && canManageServices">No monitors here</template>
                <template v-else>No monitors yet</template>
              </h3>
              <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
                Use <strong>Monitor a website</strong> to check your first URL.
              </p>
            </div>
          </section>
        </template>

        <ServiceEditor
          v-if="user && editing"
          :slug="editing.slug"
          @close="editing = null"
          @saved="onChanged"
        />

        <ConfirmDialog
          v-if="user && removing"
          heading="Delete monitor"
          :message="removalMessage(removing)"
          confirm-label="Delete"
          :busy="removeBusy"
          :error="removeError"
          @cancel="removing = null"
          @confirm="confirmRemove"
        />

        <ConfirmDialog
          v-if="user && removingComponent"
          heading="Delete component"
          :message="`${removingComponent.component.name} is removed from ${removingComponent.monitor.name}. Its history is kept.`"
          confirm-label="Delete"
          :busy="removeComponentBusy"
          :error="removeComponentError"
          @cancel="removingComponent = null"
          @confirm="confirmRemoveComponent"
        />

        <ConfirmDialog
          v-if="user && purging"
          heading="Force delete"
          :message="purgeMessage(purging)"
          confirm-label="Force delete"
          :busy="purgeBusy"
          :error="purgeError"
          @cancel="purging = null"
          @confirm="confirmPurge"
        />
      </div>
    </div>
  </ClientOnly>
</template>
