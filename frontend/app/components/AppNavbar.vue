<script setup lang="ts">
import type { FeedNotification } from '~/types/api'

const { user, isAdmin, canManageServices, signOut } = useAuth()
const { unread, loadUnread, setUnread } = useNotifications()
const { showToast } = useToast()
const route = useRoute()

const openMenu = ref<'service' | 'tools' | 'account' | 'notif' | 'nav' | null>(null)

// The quick feed under the bell is read when the menu opens rather than on every
// page, so the count stays the only notification request most pages make.
const feed = ref<FeedNotification[]>([])
const feedLoading = ref(false)
const markingAll = ref(false)

const recent = computed(() => feed.value.slice(0, 5))

// The session is loaded in the browser, so the badge follows the same state the
// menus do. A signed out visitor leaves no count behind.
watch(
  user,
  (value) => {
    if (value) {
      if (import.meta.client) void loadUnread()
      return
    }
    setUnread(0)
    feed.value = []
  },
  { immediate: true },
)

watch(openMenu, (value) => {
  if (value === 'notif') void loadFeed()
})

watch(
  () => route.fullPath,
  () => {
    openMenu.value = null
  },
)

function toggle(menu: 'service' | 'tools' | 'account' | 'notif' | 'nav') {
  openMenu.value = openMenu.value === menu ? null : menu
}

// Escape closes whichever menu is open, as the preview does.
function onKey(event: KeyboardEvent) {
  if (event.key === 'Escape') openMenu.value = null
}

onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))

async function loadFeed() {
  if (feedLoading.value) return

  feedLoading.value = true
  try {
    const res = await $fetch<{ notifications: FeedNotification[]; unread: number }>(
      '/api/v1/notifications',
    )
    feed.value = res.notifications
    setUnread(res.unread)
  } catch {
    // The bell is not the place for an error banner. Opening the page says what
    // went wrong and offers the retry.
  } finally {
    feedLoading.value = false
  }
}

function notifLink(item: FeedNotification) {
  if (item.serviceSlug) {
    return item.serviceVisibility === 'private'
      ? `/manage/services/${item.serviceSlug}`
      : `/${item.serviceSlug}`
  }
  if (item.alertId) {
    return canManageServices.value ? `/alerts/all#alert-${item.alertId}` : '/alerts'
  }
  return '/notifications'
}

async function markNotifRead(item: FeedNotification) {
  if (item.readAt) return

  try {
    await $fetch(`/api/v1/notifications/${item.id}`, {
      method: 'PATCH',
      body: { read: true },
    })
    item.readAt = new Date().toISOString()
    setUnread(unread.value - 1)
  } catch {
    // Following the notification link is still useful, so a failed mark-read is
    // left to the page's own error state.
  }
}

async function markAllRead() {
  if (markingAll.value) return

  markingAll.value = true
  try {
    await $fetch('/api/v1/notifications/read', { method: 'POST' })
    const now = new Date().toISOString()
    feed.value = feed.value.map((item) => ({ ...item, readAt: item.readAt ?? now }))
    setUnread(0)
    showToast('All notifications marked as read.')
  } catch {
    // Nothing changes on the page; the count stays, so the action can be tried
    // again from the same menu.
  } finally {
    markingAll.value = false
  }
}

// One list of destinations, rendered twice: as dropdowns on a wide screen and as
// a single panel on a narrow one. Written once so the two cannot drift apart.
const serviceLinks = [
  { label: 'Add service', to: '/manage/services/new', icon: 'plus' },
  { label: 'List services', to: '/manage/services', icon: 'layers' },
  { label: 'Groups', to: '/groups', icon: 'users' },
  { label: 'All alerts', to: '/alerts/all', icon: 'bell' },
  { label: 'Profiles', to: '/manage/services/profiles', icon: 'code' },
]

// The tools menu is staff's, because the healthcheck belongs to both staff
// roles. Broadcasting stays admin's, so that entry is only in the list for one.
const toolLinks = computed(() => [
  ...(isAdmin.value
    ? [{ label: 'Broadcast notification', to: '/tools', icon: 'mail' }]
    : []),
  { label: 'Healthcheck', to: '/tools/healthcheck', icon: 'activity' },
])

const accountLinks = [
  { label: 'Edit profile', to: '/account/profile', icon: 'users' },
  { label: 'Change password', to: '/account/password', icon: 'lock' },
  { label: 'Linked logins', to: '/account/logins', icon: 'link' },
]

const initial = computed(() => user.value?.name.trim().charAt(0).toUpperCase() || '?')

async function onSignOut() {
  openMenu.value = null
  await signOut()
  await navigateTo('/')
}
</script>

<template>
  <div class="relative">
    <header class="site-header sticky top-0 z-40">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav class="navbar site-navbar" aria-label="Main navigation">
          <div class="flex w-full flex-wrap items-center gap-x-2 gap-y-0 lg:flex-nowrap lg:gap-4">
            <SiteBrand class="me-auto lg:me-0" />

            <!-- ClientOnly is required, not cosmetic: the session is fetched in the
                 browser, so rendering this from the server would either leak one
                 visitor's session into the cached page or break hydration. The
                 theme switch is in here for the same kind of reason: the server
                 cannot know the visitor's saved theme, and the page it renders
                 is cached and handed to every visitor, so a switch rendered on
                 the server would be the one of whoever the cached page was
                 rendered for. -->
            <ClientOnly>
              <div class="hidden min-w-0 items-center gap-0.5 lg:flex lg:flex-1 lg:justify-end">
                <!-- Public and account links sit on the right, next to the
                     controls, as in the reviewed preview. -->
                <NuxtLink v-if="isAdmin" to="/users" class="nav-link">Users</NuxtLink>

                <NuxtLink v-if="user" to="/alerts" class="nav-link">Alerts</NuxtLink>

                <NuxtLink to="/services" class="nav-link">All services</NuxtLink>

                <!-- Self-monitored sites live apart from the status-page services
                     and are public to read. -->
                <NuxtLink to="/monitors" class="nav-link">Monitor</NuxtLink>

                <!-- A subscriber looks after the services they added from the same
                     list, which is the menu entry the staff reach through Service. -->
                <NuxtLink v-if="user && !canManageServices" to="/manage/services" class="nav-link">
                  My services
                </NuxtLink>

                <NuxtLink to="/contact" class="nav-link">Contact</NuxtLink>

                <!-- One menu per concern. Service is where the people who run the
                     catalogue manage it, and the account menu belongs to whoever
                     is signed in. -->
                <template v-if="user">
                  <div v-if="canManageServices" class="relative">
                    <button
                      type="button"
                      class="nav-link"
                      :aria-expanded="openMenu === 'service'"
                      @click="toggle('service')"
                    >
                      Service
                      <AppIcon name="chevron-down" class="size-3 opacity-60" />
                    </button>
                    <ul
                      v-if="openMenu === 'service'"
                      class="absolute right-0 z-50 mt-2 w-60 rounded-xl border border-base-300 bg-base-100 p-1.5 shadow-xl"
                    >
                      <li v-for="l in serviceLinks" :key="l.to">
                        <NuxtLink
                          :to="l.to"
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-xs font-medium hover:bg-base-200"
                        >
                          <span
                            class="grid size-6 place-items-center rounded-md bg-primary/10 text-primary"
                          >
                            <AppIcon :name="l.icon" class="size-3.5" />
                          </span>
                          {{ l.label }}
                        </NuxtLink>
                      </li>
                    </ul>
                  </div>

                  <div v-if="canManageServices" class="relative">
                    <button
                      type="button"
                      class="nav-link"
                      :aria-expanded="openMenu === 'tools'"
                      @click="toggle('tools')"
                    >
                      Tools
                      <AppIcon name="chevron-down" class="size-3 opacity-60" />
                    </button>
                    <ul
                      v-if="openMenu === 'tools'"
                      class="absolute right-0 z-50 mt-2 w-60 rounded-xl border border-base-300 bg-base-100 p-1.5 shadow-xl"
                    >
                      <li v-for="l in toolLinks" :key="l.to">
                        <NuxtLink
                          :to="l.to"
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-xs font-medium hover:bg-base-200"
                        >
                          <span
                            class="grid size-6 place-items-center rounded-md bg-primary/10 text-primary"
                          >
                            <AppIcon :name="l.icon" class="size-3.5" />
                          </span>
                          {{ l.label }}
                        </NuxtLink>
                      </li>
                    </ul>
                  </div>
                </template>

                <!-- A visitor without an account gets these instead of the menus
                     below. They are also repeated in the mobile panel. -->
                <NuxtLink v-if="!user" to="/login" class="nav-link">Sign in</NuxtLink>
                <NuxtLink v-if="!user" to="/register" class="btn btn-primary btn-sm h-9">
                  Create account
                </NuxtLink>
              </div>
            </ClientOnly>

            <div class="flex shrink-0 items-center gap-1">
              <!-- Account menu (FlyonUI dropdown). It stays beside the bell at every
                   width, as in the preview; only the name is dropped on a phone. -->
              <ClientOnly>
                <div v-if="user" class="relative">
                  <button
                    type="button"
                    class="account-toggle"
                    aria-haspopup="menu"
                    :aria-expanded="openMenu === 'account'"
                    :aria-label="`Account menu for ${user.name}`"
                    @click="toggle('account')"
                  >
                    <span class="account-avatar" aria-hidden="true">{{ initial }}</span>
                    <span class="hidden max-w-[8rem] truncate text-xs font-semibold sm:inline">
                      {{ user.name }}
                    </span>
                    <AppIcon
                      name="chevron-down"
                      class="hidden size-3.5 text-base-content/35 sm:block"
                    />
                  </button>
                  <ul v-if="openMenu === 'account'" class="account-menu mt-2" role="menu">
                    <li class="dropdown-header" role="presentation">
                      <span class="flex items-center gap-2.5">
                        <span class="account-avatar" aria-hidden="true">{{ initial }}</span>
                        <span class="min-w-0">
                          <span class="block text-sm leading-tight font-semibold text-base-content">
                            {{ user.name }}
                          </span>
                          <span
                            class="mt-0.5 block truncate text-[11px] font-normal text-base-content/45"
                          >
                            {{ user.email }} ({{ user.role }})
                          </span>
                        </span>
                      </span>
                    </li>
                    <li v-for="l in accountLinks" :key="l.to" role="none">
                      <NuxtLink :to="l.to" class="dropdown-item" role="menuitem">
                        <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                        {{ l.label }}
                      </NuxtLink>
                    </li>
                    <li class="dropdown-divider" role="separator" />
                    <li role="none">
                      <button
                        type="button"
                        class="dropdown-item text-error"
                        role="menuitem"
                        @click="onSignOut"
                      >
                        Sign out
                      </button>
                    </li>
                  </ul>
                </div>

                <!-- The bell links to the notifications page and carries the unread
                     count; the chevron opens the first few rows in place. -->
                <div v-if="user" class="relative flex items-center" data-notifications>
                  <NuxtLink
                    to="/notifications"
                    class="nav-icon-btn"
                    :aria-label="unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'"
                  >
                    <AppIcon name="bell" class="size-[18px]" />
                    <span v-if="unread > 0" class="notif-badge" aria-hidden="true">
                      {{ unread > 99 ? '99+' : unread }}
                    </span>
                  </NuxtLink>
                  <button
                    type="button"
                    class="notif-chevron"
                    aria-label="Quick notifications preview"
                    aria-haspopup="menu"
                    :aria-expanded="openMenu === 'notif'"
                    @click="toggle('notif')"
                  >
                    <AppIcon name="chevron-down" class="size-3" />
                  </button>

                  <div
                    v-if="openMenu === 'notif'"
                    class="notif-menu"
                    role="menu"
                    aria-label="Notifications"
                  >
                    <div
                      class="flex items-start justify-between gap-3 border-b border-base-300/70 px-4 py-3"
                    >
                      <div>
                        <p class="text-sm font-bold tracking-tight">Notifications</p>
                        <p class="mt-0.5 text-[11px] text-base-content/45">
                          {{ unread ? `${unread} unread` : 'All caught up' }} · alert changes
                          &amp; notices
                        </p>
                      </div>
                      <button
                        type="button"
                        class="shrink-0 text-[11px] font-semibold text-primary hover:underline disabled:opacity-40"
                        :disabled="markingAll || unread === 0"
                        @click="markAllRead"
                      >
                        Mark all as read
                      </button>
                    </div>

                    <div class="max-h-80 divide-y divide-base-300/55 overflow-auto">
                      <div v-if="feedLoading" class="px-4 py-7 text-center text-xs text-base-content/45">
                        <span class="loading loading-spinner loading-xs" />
                      </div>
                      <p
                        v-else-if="!recent.length"
                        class="px-4 py-7 text-center text-xs text-base-content/45"
                      >
                        You're all caught up. No notifications right now.
                      </p>
                      <template v-else>
                        <NuxtLink
                          v-for="item in recent"
                          :key="item.id"
                          :to="notifLink(item)"
                          class="notif-item"
                          role="menuitem"
                          @click="markNotifRead(item)"
                        >
                          <span class="notif-dot" :class="item.readAt ? 'is-read' : ''" />
                          <span class="min-w-0 flex-1">
                            <span
                              class="block text-xs leading-snug font-semibold"
                              :class="item.readAt ? 'text-base-content/75' : 'text-base-content'"
                            >
                              {{ item.title }}
                            </span>
                            <span class="mt-0.5 block text-[11px] text-base-content/45">
                              {{ item.serviceName || 'DownRadar' }}
                              <span v-if="item.serviceRegion" class="suggestion-code">{{ item.serviceRegion }}</span>
                              ·
                              <LiveAgo :at="item.createdAt" />
                            </span>
                          </span>
                        </NuxtLink>
                      </template>
                    </div>

                    <div
                      class="flex items-center justify-between gap-2 border-t border-base-300/70 px-4 py-2.5"
                    >
                      <span class="text-[10px] text-base-content/40">Recent notifications</span>
                      <NuxtLink
                        to="/notifications"
                        class="inline-flex items-center gap-1 text-[11px] font-semibold text-primary hover:underline"
                      >
                        Open notifications
                      </NuxtLink>
                    </div>
                  </div>
                </div>

                <!-- The first control on a narrow screen is the saved theme switch. -->
                <ThemeToggle />

                <NuxtLink v-if="!user" to="/login" class="nav-link lg:hidden">Sign in</NuxtLink>

                <!-- Narrow screens get one panel instead of the dropdowns, for a
                     visitor with an account and one without alike. It joins the
                     header's own flex row, so it sits under the bar and pushes the
                     page down rather than covering it. -->
                <button
                  type="button"
                  class="btn btn-outline btn-sm btn-square border-base-300 bg-base-100 lg:hidden"
                  :aria-expanded="openMenu === 'nav'"
                  aria-label="Menu"
                  @click="toggle('nav')"
                >
                  <AppIcon :name="openMenu === 'nav' ? 'x' : 'menu'" />
                </button>
              </ClientOnly>
            </div>

            <ClientOnly>
              <div
                v-if="openMenu === 'nav'"
                class="order-3 mt-3 mb-4 w-full basis-full overflow-hidden rounded-xl border border-base-300/70 bg-base-100 transition-[height] duration-300 lg:hidden"
              >
                <div class="flex flex-col gap-1 px-2 pt-3 pb-8">
                  <NuxtLink v-if="user" to="/alerts" class="nav-link justify-start pl-4">
                    Alerts
                  </NuxtLink>

                  <NuxtLink to="/services" class="nav-link justify-start pl-4">All services</NuxtLink>

                  <NuxtLink to="/monitors" class="nav-link justify-start pl-4">Monitor</NuxtLink>

                  <NuxtLink
                    v-if="user && !canManageServices"
                    to="/manage/services"
                    class="nav-link justify-start pl-4"
                  >
                    My services
                  </NuxtLink>

                  <NuxtLink v-if="isAdmin" to="/users" class="nav-link justify-start pl-4">
                    Users
                  </NuxtLink>

                  <NuxtLink to="/contact" class="nav-link justify-start pl-4">Contact</NuxtLink>

                  <template v-if="canManageServices">
                    <p
                      class="flex h-8 items-center px-2 text-[10px] font-bold tracking-[0.12em] text-base-content/35 uppercase"
                    >
                      Service
                    </p>
                    <NuxtLink
                      v-for="l in serviceLinks"
                      :key="l.to"
                      :to="l.to"
                      class="nav-link justify-start gap-2 pl-4"
                    >
                      <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                      {{ l.label }}
                    </NuxtLink>
                  </template>

                  <template v-if="canManageServices">
                    <p
                      class="flex h-8 items-center px-2 text-[10px] font-bold tracking-[0.12em] text-base-content/35 uppercase"
                    >
                      Tools
                    </p>
                    <NuxtLink
                      v-for="l in toolLinks"
                      :key="l.to"
                      :to="l.to"
                      class="nav-link justify-start gap-2 pl-4"
                    >
                      <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                      {{ l.label }}
                    </NuxtLink>
                  </template>

                  <!-- Signed in, the account menu beside the bell carries these
                       links, so the panel does not repeat them. -->
                  <template v-if="!user">
                    <div class="my-2 border-t border-base-300" />
                    <NuxtLink to="/login" class="nav-link justify-start pl-4">Sign in</NuxtLink>
                    <NuxtLink to="/register" class="btn btn-primary btn-sm mt-1 w-full">
                      Create account
                    </NuxtLink>
                  </template>
                </div>
              </div>
            </ClientOnly>
          </div>
        </nav>
      </div>
    </header>

    <ClientOnly>
      <div v-if="openMenu" class="fixed inset-0 z-30" @click="openMenu = null" />
    </ClientOnly>
  </div>
</template>
