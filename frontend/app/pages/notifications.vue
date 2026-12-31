<script setup lang="ts">
import type { FeedNotification } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Notifications', robots: 'noindex, nofollow' })

const { canManageServices } = useAuth()
const {
  unread,
  feed: notifications,
  feedLoaded: loaded,
  feedLoading: loading,
  feedError: loadError,
  connected: liveConnected,
  unavailable: liveUnavailable,
  loadFeed,
  refresh,
  setRead: setReadShared,
  remove: removeShared,
  markAllRead: markAllReadShared,
  clearAll: clearAllShared,
} = useNotifications()
const { showToast } = useToast()

const error = ref('')
const refreshing = ref(false)
const markingAll = ref(false)
const marking = ref<number | null>(null)
const deleting = ref<number | null>(null)
const confirmingClear = ref(false)
const clearing = ref(false)
const clearError = ref('')

// All, unread and read are the three questions this page answers; the counts on
// the tabs are what picking one would show.
type Filter = 'all' | 'unread' | 'read'
const filter = ref<Filter>('all')

const filters: { value: Filter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'unread', label: 'Unread' },
  { value: 'read', label: 'Read' },
]

const counts = computed(() => {
  const total = notifications.value.length
  const unreadCount = notifications.value.filter((item) => !item.readAt).length
  return { all: total, unread: unreadCount, read: total - unreadCount }
})

const visible = computed(() => {
  if (filter.value === 'unread') return notifications.value.filter((item) => !item.readAt)
  if (filter.value === 'read') return notifications.value.filter((item) => item.readAt)
  return notifications.value
})

onMounted(() => {
  void load()
})

async function load() {
  error.value = ''
  await loadFeed()
}

async function manualRefresh() {
  if (refreshing.value) return
  refreshing.value = true
  error.value = ''
  try {
    await refresh({ forceFeed: true })
  } finally {
    refreshing.value = false
  }
}

async function setRead(item: FeedNotification, read: boolean) {
  if (Boolean(item.readAt) === read || marking.value !== null) return

  marking.value = item.id
  try {
    await setReadShared(item.id, read)
    showToast(read ? 'Notification marked as read.' : 'Notification marked as unread.')
  } catch (err) {
    error.value = apiError(
      err,
      read ? 'Could not mark the notification as read.' : 'Could not mark the notification as unread.',
    )
  } finally {
    marking.value = null
  }
}

// Following a link marks the notice read in the background; the page it leads to
// is already the useful answer if the request fails.
function markRead(item: FeedNotification) {
  if (!item.readAt) void setRead(item, true)
}

async function remove(item: FeedNotification) {
  if (deleting.value !== null) return

  deleting.value = item.id
  error.value = ''
  try {
    await removeShared(item.id)
    showToast('Notification dismissed.')
  } catch (err) {
    error.value = apiError(err, 'Could not delete the notification.')
  } finally {
    deleting.value = null
  }
}

async function markAllRead() {
  markingAll.value = true
  error.value = ''

  try {
    const updated = await markAllReadShared()
    showToast(
      updated === 0
        ? 'There was nothing unread.'
        : updated === 1
          ? '1 notification marked as read.'
          : `${updated} notifications marked as read.`,
    )
  } catch (err) {
    error.value = apiError(err, 'Could not mark your notifications as read.')
  } finally {
    markingAll.value = false
  }
}

function askClearAll() {
  clearError.value = ''
  confirmingClear.value = true
}

async function clearAll() {
  clearing.value = true
  clearError.value = ''
  error.value = ''

  try {
    const deleted = await clearAllShared()
    confirmingClear.value = false
    showToast(
      deleted === 0
        ? 'There was nothing to clear.'
        : deleted === 1
          ? '1 notification cleared.'
          : `${deleted} notifications cleared.`,
    )
  } catch (err) {
    clearError.value = apiError(err, 'Could not clear your notifications.')
  } finally {
    clearing.value = false
  }
}

function serviceLink(item: FeedNotification) {
  if (!item.serviceSlug) return ''
  return item.serviceVisibility === 'private'
    ? `/manage/services/${item.serviceSlug}`
    : `/${item.serviceSlug}`
}

function alertLink(item: FeedNotification) {
  if (!item.alertId) return ''
  return canManageServices.value ? `/alerts/all#alert-${item.alertId}` : '/alerts'
}

function incidentLink(item: FeedNotification) {
  if (!item.incidentTitle && !item.incidentUrl) return ''
  if (item.incidentUrl) return item.incidentUrl
  const service = serviceLink(item)
  return service ? `${service}?tab=incidents` : ''
}

function incidentMeta(item: FeedNotification) {
  const status = incidentStatusLabel(item.incidentStatus)
  const impact = incidentImpactLabel(item.incidentImpact)
  if (status && impact) return `${status} · Impact: ${impact}`
  if (status) return status
  if (impact) return `Impact: ${impact}`
  return ''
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
            <li aria-current="page" class="font-medium text-base-content/70">Notifications</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="bell-ring" class="size-5" />
            </span>
            <div>
              <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                Notifications
              </h1>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                Alert changes, site announcements, and operational notices, in one place.
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <button
            type="button"
            class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
            :disabled="refreshing"
            @click="manualRefresh"
          >
            <span v-if="refreshing" class="loading loading-spinner loading-xs" />
            <AppIcon v-else name="refresh" class="size-3.5" />
            Refresh
          </button>
          <button
            type="button"
            class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
            :disabled="markingAll || counts.unread === 0"
            @click="markAllRead"
          >
            <span v-if="markingAll" class="loading loading-spinner loading-xs" />
            <AppIcon v-else name="check" class="size-3.5" />
            Mark all as read
          </button>
          <button
            type="button"
            class="btn btn-text btn-sm h-9 gap-1.5 px-3 font-semibold text-error hover:bg-error/8"
            :disabled="!notifications.length"
            @click="askClearAll"
          >
            <AppIcon name="x" class="size-3.5" />
            Clear all
          </button>
        </div>
      </div>

      <AlertBox
        v-if="error || loadError"
        tone="error"
        title="Could not load your notifications"
        class="mt-5"
      >
        {{ error || loadError }}
      </AlertBox>
      <div
        class="mt-6 flex flex-col gap-3 rounded-2xl border border-base-300 bg-base-100 p-3 shadow-sm sm:flex-row sm:items-center sm:justify-between"
      >
        <div
          class="tabs tabs-bordered detail-tabs w-full sm:w-auto"
          role="tablist"
          aria-label="Filter notifications"
        >
          <button
            v-for="option in filters"
            :key="option.value"
            type="button"
            role="tab"
            class="tab gap-2 whitespace-nowrap"
            :class="filter === option.value ? 'tab-active' : ''"
            :aria-selected="filter === option.value"
            @click="filter = option.value"
          >
            {{ option.label }}
            <span
              class="tab-count-badge"
              :class="option.value === 'unread' && counts.unread ? 'is-alert' : ''"
            >
              {{ counts[option.value] }}
            </span>
          </button>
        </div>
        <p class="px-1 text-xs font-medium text-base-content/45" aria-live="polite">
          <template v-if="loading && !loaded">Loading notifications…</template>
          <template v-else-if="!counts.all">No notifications</template>
          <template v-else>
            Showing {{ visible.length }} of {{ counts.all }} · {{ counts.unread }} unread
          </template>
        </p>
      </div>

      <div
        v-if="liveUnavailable"
        class="mt-3 flex flex-col gap-2 rounded-xl border border-warning/40 bg-warning/10 px-4 py-3 text-xs text-base-content/70 sm:flex-row sm:items-center sm:justify-between"
        role="status"
      >
        <p class="flex items-start gap-2 sm:items-center">
          <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0 sm:mt-0" />
          <span>
            Live updates are unavailable right now. This page refreshes on its own and when you
            come back to it, or you can refresh it now.
          </span>
        </p>
        <button
          type="button"
          class="btn btn-outline btn-xs h-7 shrink-0 gap-1.5 border-base-300 bg-base-100"
          :disabled="refreshing"
          @click="manualRefresh"
        >
          <span v-if="refreshing" class="loading loading-spinner loading-xs" />
          <AppIcon v-else name="refresh" class="size-3" />
          Refresh
        </button>
      </div>
      <p
        v-else-if="liveConnected"
        class="mt-3 flex items-center gap-1.5 px-1 text-[11px] font-medium text-base-content/40"
        aria-live="polite"
      >
        <span class="live-dot live-dot-sm" aria-hidden="true" />
        Live · new notifications appear here as they arrive
      </p>

      <div v-if="loading && !loaded" class="mt-4 flex justify-center py-16">
        <span class="loading loading-spinner" />
      </div>

      <section
        v-else-if="!visible.length"
        class="empty-state mt-4 rounded-2xl px-6 py-16 text-center"
        aria-live="polite"
      >
        <span
          class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
        >
          <AppIcon name="circle-check" class="size-6" />
        </span>
        <h2 class="mt-4 text-base font-bold tracking-tight">
          <template v-if="filter === 'unread'">Nothing unread</template>
          <template v-else-if="filter === 'read'">Nothing read yet</template>
          <template v-else>You're all caught up</template>
        </h2>
        <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
          <template v-if="filter !== 'all'">
            Try the All tab to see every notification in your feed.
          </template>
          <template v-else>
            There are no notifications right now. New alerts, announcements and operational notices
            will appear here.
          </template>
        </p>
        <button
          v-if="filter !== 'all'"
          type="button"
          class="btn btn-outline btn-sm mt-5 gap-1.5 border-base-300 bg-base-100"
          @click="filter = 'all'"
        >
          Show all notifications
        </button>
      </section>

      <section v-else class="mt-4 space-y-3" aria-label="Notifications list">
        <article
          v-for="item in visible"
          :key="item.id"
          class="notif-page-card"
          :class="item.readAt ? 'is-read' : ''"
        >
          <span class="notif-page-dot" aria-hidden="true" />
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-start justify-between gap-x-3 gap-y-1">
              <h2 class="notif-page-title">
                {{ item.title }}
                <span
                  v-if="item.eventKind === 'incident_updated'"
                  class="badge badge-soft badge-info badge-xs ml-1 align-middle"
                >Beta</span>
              </h2>
              <LiveAgo
                :at="item.createdAt"
                class="shrink-0 pt-0.5 text-[11px] font-medium text-base-content/40"
              />
            </div>
            <p class="notif-page-body">{{ item.body }}</p>
            <div
              v-if="item.eventKind === 'status' && item.incidentTitle"
              class="notif-incident-context"
            >
              <div class="min-w-0">
                <p class="notif-incident-label">Active incident</p>
                <p class="notif-incident-title">{{ item.incidentTitle }}</p>
                <p v-if="incidentMeta(item)" class="notif-incident-meta">{{ incidentMeta(item) }}</p>
              </div>
              <a
                v-if="incidentLink(item)"
                :href="incidentLink(item)"
                class="notif-incident-link"
                @click="markRead(item)"
              >
                View incident &rarr;
              </a>
            </div>
            <div class="notif-page-meta">
              <NuxtLink
                v-if="serviceLink(item)"
                :to="serviceLink(item)"
                class="inline-flex items-center gap-1 font-semibold text-primary hover:underline"
                @click="markRead(item)"
              >
                {{ item.serviceName || 'Open service' }}
                <span v-if="item.serviceRegion" class="suggestion-code">{{ item.serviceRegion }}</span>
              </NuxtLink>
              <span
                v-if="serviceLink(item) && (alertLink(item) || (item.eventKind && item.eventKind !== 'status' && incidentLink(item)))"
                class="size-1 rounded-full bg-base-content/20"
              />
              <a
                v-if="item.eventKind && item.eventKind !== 'status' && incidentLink(item)"
                :href="incidentLink(item)"
                class="inline-flex items-center gap-1 font-semibold text-primary hover:underline"
                @click="markRead(item)"
              >
                View incident
              </a>
              <span
                v-if="item.eventKind && item.eventKind !== 'status' && incidentLink(item) && alertLink(item)"
                class="size-1 rounded-full bg-base-content/20"
              />
              <NuxtLink
                v-if="alertLink(item)"
                :to="alertLink(item)"
                class="inline-flex items-center gap-1 font-semibold text-primary hover:underline"
                @click="markRead(item)"
              >
                View alert
              </NuxtLink>
              <button
                type="button"
                class="inline-flex items-center gap-1 font-semibold disabled:opacity-50"
                :class="
                  item.readAt
                    ? 'text-base-content/45 hover:text-primary'
                    : 'text-primary hover:underline'
                "
                :disabled="marking === item.id"
                @click="setRead(item, !item.readAt)"
              >
                <span v-if="marking === item.id" class="loading loading-spinner loading-xs" />
                <AppIcon v-else :name="item.readAt ? 'refresh' : 'check'" class="size-3" />
                {{ item.readAt ? 'Mark as unread' : 'Mark as read' }}
              </button>
              <span v-if="item.readAt" class="badge badge-soft badge-secondary badge-xs">Read</span>
              <span v-else class="badge badge-soft badge-primary badge-xs">Unread</span>
            </div>
          </div>
          <button
            type="button"
            class="btn btn-text btn-xs btn-circle h-7 w-7 shrink-0 text-base-content/35 hover:bg-error/10 hover:text-error"
            :aria-label="`Dismiss notification: ${item.title}`"
            title="Dismiss"
            :disabled="deleting === item.id"
            @click="remove(item)"
          >
            <span v-if="deleting === item.id" class="loading loading-spinner loading-xs" />
            <AppIcon v-else name="x" class="size-4" />
          </button>
        </article>
      </section>

      <div
        class="mt-8 flex flex-col gap-2 rounded-2xl border border-base-300/70 bg-base-100/50 p-4 text-[11px] leading-relaxed text-base-content/45 sm:flex-row sm:items-center sm:justify-between"
      >
        <p class="flex items-start gap-2 sm:items-center">
          <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0 sm:mt-0" />
          <span>
            Every notice in this feed belongs to your account. Clearing it here leaves everyone
            else's copy alone.
          </span>
        </p>
        <NuxtLink
          to="/services"
          class="inline-flex shrink-0 items-center gap-1 font-semibold text-primary hover:underline"
        >
          Browse all services
        </NuxtLink>
      </div>

      <ConfirmDialog
        v-if="confirmingClear"
        heading="Clear notifications"
        message="Every notification is removed from your feed. Your copies are deleted and cannot be brought back; the same notices stay in everyone else's feed."
        confirm-label="Clear all"
        :busy="clearing"
        :error="clearError"
        @cancel="confirmingClear = false"
        @confirm="clearAll"
      />
    </div>
  </div>
</template>
