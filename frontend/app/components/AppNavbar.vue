<script setup lang="ts">
const { user, isAdmin, canManageServices, signOut } = useAuth()
const { unread, loadUnread, setUnread } = useNotifications()
const route = useRoute()

const openMenu = ref<'service' | 'tools' | 'account' | 'nav' | null>(null)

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
  },
  { immediate: true },
)

watch(
  () => route.fullPath,
  () => {
    openMenu.value = null
  },
)

function toggle(menu: 'service' | 'tools' | 'account' | 'nav') {
  openMenu.value = openMenu.value === menu ? null : menu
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

const toolLinks = [{ label: 'Broadcast notification', to: '/tools', icon: 'mail' }]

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
          <div class="flex w-full items-center gap-4">
            <SiteBrand />

            <div class="flex min-w-0 flex-1 items-center justify-end gap-1">
              <!-- ClientOnly is required, not cosmetic: the session is fetched in the
                   browser, so rendering this from the server would either leak one
                   visitor's session into the cached page or break hydration. The
                   theme switch is in here for the same kind of reason: the server
                   cannot know the visitor's saved theme, and the page it renders
                   is cached and handed to every visitor, so a switch rendered on
                   the server would be the one of whoever the cached page was
                   rendered for. -->
              <ClientOnly>
                <div class="hidden min-w-0 items-center gap-0.5 md:flex">
                  <!-- Public and account links sit on the right, next to the
                       controls, as in the reviewed preview. -->
                  <NuxtLink v-if="isAdmin" to="/users" class="nav-link">
                    Users
                  </NuxtLink>

                  <NuxtLink v-if="user" to="/alerts" class="nav-link">
                    Alerts
                  </NuxtLink>

                  <NuxtLink to="/services" class="nav-link">All services</NuxtLink>

                  <!-- Self-monitored sites live apart from the status-page services
                       and are public to read. -->
                  <NuxtLink to="/monitors" class="nav-link">Monitor</NuxtLink>

                  <!-- A subscriber looks after the services they added from the same
                       list, which is the menu entry the staff reach through Service. -->
                  <NuxtLink
                    v-if="user && !canManageServices"
                    to="/manage/services"
                    class="nav-link"
                  >
                    My services
                  </NuxtLink>

                  <NuxtLink to="/contact" class="nav-link">Contact</NuxtLink>

                  <!-- A visitor without an account gets these instead of the menus
                       below. They are also repeated in the mobile panel. -->
                  <NuxtLink v-if="!user" to="/login" class="nav-link">
                    Sign in
                  </NuxtLink>
                  <NuxtLink
                    v-if="!user"
                    to="/register"
                    class="btn btn-primary btn-sm h-9"
                  >
                    Create account
                  </NuxtLink>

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
                            <span class="grid size-6 place-items-center rounded-md bg-primary/10 text-primary">
                              <AppIcon :name="l.icon" class="size-3.5" />
                            </span>
                            {{ l.label }}
                          </NuxtLink>
                        </li>
                      </ul>
                    </div>

                    <div v-if="isAdmin" class="relative">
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
                            <span class="grid size-6 place-items-center rounded-md bg-primary/10 text-primary">
                              <AppIcon :name="l.icon" class="size-3.5" />
                            </span>
                            {{ l.label }}
                          </NuxtLink>
                        </li>
                      </ul>
                    </div>

                    <div class="relative">
                      <button
                        type="button"
                        class="account-toggle"
                        aria-haspopup="menu"
                        :aria-expanded="openMenu === 'account'"
                        :aria-label="`Account menu for ${user.name}`"
                        @click="toggle('account')"
                      >
                        <span class="account-avatar" aria-hidden="true">{{ initial }}</span>
                        <span class="hidden max-w-[8rem] truncate text-xs font-semibold lg:inline">
                          {{ user.name }}
                        </span>
                        <AppIcon name="chevron-down" class="hidden size-3.5 text-base-content/35 lg:block" />
                      </button>
                      <ul
                        v-if="openMenu === 'account'"
                        class="account-menu mt-2"
                        role="menu"
                      >
                        <li class="dropdown-header" role="presentation">
                          <span class="flex items-center gap-2.5">
                            <span class="account-avatar" aria-hidden="true">{{ initial }}</span>
                            <span class="min-w-0">
                              <span class="block text-sm font-semibold leading-tight text-base-content">
                                {{ user.name }}
                              </span>
                              <span class="mt-0.5 block truncate text-[11px] font-normal text-base-content/45">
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
                  </template>
                </div>

                <div class="flex shrink-0 items-center gap-1">
                  <!-- The bell links to the notifications page and carries the
                       unread count, so the feed itself stays a page. -->
                  <div v-if="user" class="relative flex items-center">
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
                  </div>

                  <!-- The first control on a narrow screen is the saved theme switch. -->
                  <ThemeToggle />

                  <NuxtLink v-if="!user" to="/login" class="nav-link md:hidden">
                    Sign in
                  </NuxtLink>

                  <!-- Narrow screens get one panel instead of the dropdowns, for a
                       visitor with an account and one without alike. The panel is a
                       child of the header wrapper, which positions it under the
                       header. -->
                  <button
                    type="button"
                    class="btn btn-outline btn-sm btn-square border-base-300 bg-base-100 md:hidden"
                    :aria-expanded="openMenu === 'nav'"
                    aria-label="Menu"
                    @click="toggle('nav')"
                  >
                    <AppIcon :name="openMenu === 'nav' ? 'x' : 'menu'" />
                  </button>
                </div>
              </ClientOnly>
            </div>
          </div>
        </nav>
      </div>
    </header>

    <ClientOnly>
      <div v-if="openMenu" class="fixed inset-0 z-30" @click="openMenu = null" />

      <div
        v-if="openMenu === 'nav'"
        class="absolute inset-x-0 top-full z-50 border-b border-base-300 bg-base-100 px-4 pb-4 pt-2 shadow-lg md:hidden"
      >
        <div class="mx-auto max-w-7xl">
          <div class="rounded-xl border border-base-300/70 bg-base-100 p-2">
            <NuxtLink
              v-if="user"
              to="/alerts"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              Alerts
            </NuxtLink>

            <NuxtLink
              to="/services"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              All services
            </NuxtLink>

            <NuxtLink
              to="/monitors"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              Monitor
            </NuxtLink>

            <NuxtLink
              v-if="user && !canManageServices"
              to="/manage/services"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              My services
            </NuxtLink>

            <NuxtLink
              v-if="isAdmin"
              to="/users"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              Users
            </NuxtLink>

            <NuxtLink
              to="/contact"
              class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
            >
              Contact
            </NuxtLink>

            <template v-if="canManageServices">
              <p class="px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-base-content/45">
                Service
              </p>
              <NuxtLink
                v-for="l in serviceLinks"
                :key="l.to"
                :to="l.to"
                class="flex items-center gap-2.5 rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
              >
                <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                {{ l.label }}
              </NuxtLink>
            </template>

            <template v-if="isAdmin">
              <p class="px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-base-content/45">
                Tools
              </p>
              <NuxtLink
                v-for="l in toolLinks"
                :key="l.to"
                :to="l.to"
                class="flex items-center gap-2.5 rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
              >
                <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                {{ l.label }}
              </NuxtLink>
            </template>

            <template v-if="user">
              <div class="my-2 border-t border-base-300" />

              <p class="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wide text-base-content/45">
                {{ user.name }} ({{ user.role }})
              </p>
              <NuxtLink
                v-for="l in accountLinks"
                :key="l.to"
                :to="l.to"
                class="flex items-center gap-2.5 rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
              >
                <AppIcon :name="l.icon" class="size-4 text-base-content/45" />
                {{ l.label }}
              </NuxtLink>
              <button
                type="button"
                class="block w-full rounded-field px-3 py-2 text-left text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
                @click="onSignOut"
              >
                Sign out
              </button>
            </template>

            <template v-else>
              <div class="my-2 border-t border-base-300" />
              <NuxtLink
                to="/login"
                class="block rounded-field px-3 py-2 text-sm font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content"
              >
                Sign in
              </NuxtLink>
              <NuxtLink to="/register" class="btn btn-primary btn-sm mt-1 w-full">
                Create account
              </NuxtLink>
            </template>
          </div>
        </div>
      </div>
    </ClientOnly>
  </div>
</template>
