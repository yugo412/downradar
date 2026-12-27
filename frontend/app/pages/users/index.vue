<script setup lang="ts">
import type { AdminUser, Role } from '~/types/api'

definePageMeta({ middleware: 'admin', ssr: false })

useSeoMeta({ title: 'Users', robots: 'noindex, nofollow' })

const { user: me } = useAuth()

type Filter = 'all' | Role

const filters: { value: Filter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'admin', label: 'Admin' },
  { value: 'moderator', label: 'Moderator' },
  { value: 'subscriber', label: 'Subscriber' },
]

const route = useRoute()
const router = useRouter()

// Every filter and the sort live in the query string, so a view can be shared,
// bookmarked, or come back with the back button.
const requested = String(route.query.role ?? 'all') as Filter
const filter = ref<Filter>(filters.some((f) => f.value === requested) ? requested : 'all')

// The input keeps its own value and the request is debounced, so typing does not
// fire one query per keystroke. The URL follows along, so a search is shareable.
const searchInput = ref(String(route.query.q ?? ''))
const search = ref(searchInput.value.trim())

const { data, pending, error, refresh } = useFetch<{ users: AdminUser[]; count: number }>(
  () => `/api/v1/users?q=${encodeURIComponent(search.value)}`,
)

// The whole list is fetched once so each role tab can count its own rows. The
// tab narrows the rows here rather than asking the API for another page.
const allUsers = computed(() => data.value?.users ?? [])
const users = computed(() =>
  filter.value === 'all'
    ? allUsers.value
    : allUsers.value.filter((u) => u.role === filter.value),
)

const filterCounts = computed(() => {
  const counts: Record<Filter, number> = {
    all: allUsers.value.length,
    admin: 0,
    moderator: 0,
    subscriber: 0,
  }
  for (const account of allUsers.value) counts[account.role] += 1
  return counts
})

// Sorting happens here rather than in the query, because every row is already in
// the page and a click should not wait for a round trip. A header sorts by itself
// first, and clicking the same one again turns it around. Until a header is
// clicked the list keeps the order the API sent, which puts disabled accounts
// last.
type SortKey = 'name' | 'role' | 'alerts' | 'status'

const sortColumns: { key: SortKey; label: string }[] = [
  { key: 'name', label: 'Account' },
  { key: 'role', label: 'Role' },
  { key: 'alerts', label: 'Alerts' },
  { key: 'status', label: 'Status' },
]

// ?sort=name&dir=desc. A key nobody knows counts as no key at all, so a
// hand-edited URL lands on the default order rather than an empty list.
function requestedSort(): SortKey | '' {
  const key = String(route.query.sort ?? '')
  return sortColumns.some((col) => col.key === key) ? (key as SortKey) : ''
}

const sortKey = ref<SortKey | ''>(requestedSort())
const sortAsc = ref(route.query.dir !== 'desc')

function sortBy(key: SortKey) {
  if (sortKey.value === key) {
    sortAsc.value = !sortAsc.value
    return
  }
  sortKey.value = key
  sortAsc.value = true
}

function sortField(target: AdminUser, key: SortKey): string | number {
  switch (key) {
    case 'name':
      return target.name
    case 'role':
      return target.role
    case 'alerts':
      return target.alerts
    case 'status':
      return target.disabledAt ? 1 : 0
  }
}

const sorted = computed(() => {
  const key = sortKey.value
  if (!key) return users.value

  const direction = sortAsc.value ? 1 : -1
  return [...users.value].sort((a, b) => {
    const left = sortField(a, key)
    const right = sortField(b, key)
    if (typeof left === 'number' && typeof right === 'number') {
      return (left - right) * direction
    }
    return String(left).localeCompare(String(right)) * direction
  })
})

// Paging is here too, beside the sorting, so turning a page does not go back to
// the API. The count under the search stays the size of the whole result, because
// that is the question a reader asks there.
const PAGE_SIZE = 25
const page = ref(1)

const pageCount = computed(() => Math.max(1, Math.ceil(sorted.value.length / PAGE_SIZE)))

// A page can lose its rows from under it, when the search narrows or an account
// is deleted. Reading it clamped, rather than leaving it pointing past the end,
// keeps the list on screen.
const currentPage = computed(() => Math.min(page.value, pageCount.value))

const paged = computed(() =>
  sorted.value.slice((currentPage.value - 1) * PAGE_SIZE, currentPage.value * PAGE_SIZE),
)

const firstRow = computed(() => (sorted.value.length ? (currentPage.value - 1) * PAGE_SIZE + 1 : 0))
const lastRow = computed(() => Math.min(currentPage.value * PAGE_SIZE, sorted.value.length))

// A filter, a search or a sort is a new list, so it starts at the top.
watch([filter, search, sortKey, sortAsc], () => {
  page.value = 1
})

// What a header says about the sort, to a reader and to a screen reader alike.
function sortState(key: SortKey) {
  if (sortKey.value !== key) return 'none'
  return sortAsc.value ? 'ascending' : 'descending'
}

// Everything Clear would put back: the role, or an order.
const clearable = computed(
  () => filter.value !== 'all' || search.value !== '' || sortKey.value !== '',
)

// Clear puts the list back to what the page opens with: every role, the search
// box, and the order the API sent.
let searchTimer: ReturnType<typeof setTimeout> | undefined

function clearList() {
  clearTimeout(searchTimer)
  filter.value = 'all'
  searchInput.value = ''
  search.value = ''
  sortKey.value = ''
  sortAsc.value = true
}

// The URL follows the page, so the view on screen is the one that can be linked
// to. Only the search term is followed the other way, because a shared link is
// how a search usually arrives.
function syncUrl() {
  const query: Record<string, string> = {}
  if (filter.value !== 'all') query.role = filter.value
  if (search.value) query.q = search.value
  if (sortKey.value) {
    query.sort = sortKey.value
    if (!sortAsc.value) query.dir = 'desc'
  }
  router.replace({ query })
}

watch(searchInput, (value) => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    search.value = value.trim()
    syncUrl()
  }, 250)
})

onBeforeUnmount(() => clearTimeout(searchTimer))

watch([filter, sortKey, sortAsc], syncUrl)

// Follow the URL when it changes from somewhere else, such as the back button.
watch(
  () => route.query.q,
  (value) => {
    const next = String(value ?? '')
    if (next !== searchInput.value.trim()) {
      searchInput.value = next
      search.value = next
    }
  },
)

const editing = ref<AdminUser | null>(null)
const removing = ref<AdminUser | null>(null)
const removeBusy = ref(false)
const removeError = ref('')
const actionError = ref('')

function isMe(target: AdminUser) {
  return target.id === me.value?.id
}

function roleClass(role: Role) {
  if (role === 'admin') return 'badge-primary'
  if (role === 'moderator') return 'badge-info'
  return 'badge-secondary'
}

async function setDisabled(target: AdminUser, disabled: boolean) {
  actionError.value = ''

  try {
    await $fetch(`/api/v1/users/${target.id}`, { method: 'PATCH', body: { disabled } })
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
  }
}

// Deleting leaves the services they added behind, with owner_id cleared, so the
// warning has to say that rather than promising a tidy removal.
function removalMessage(target: AdminUser | null) {
  if (!target) return ''

  const base = `${target.name} (${target.email}) is removed for good, and any session they have ends.`
  if (target.services === 0) return base

  const many = target.services > 1
  return `${base} The ${target.services} service${many ? 's' : ''} they added ${many ? 'stay' : 'stays'} in the catalogue, with the owner cleared.`
}

async function confirmRemove() {
  if (!removing.value) return

  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/users/${removing.value.id}`, { method: 'DELETE' })
    removing.value = null
    await refresh()
  } catch (err) {
    removeError.value = apiError(err)
  } finally {
    removeBusy.value = false
  }
}

async function onSaved() {
  editing.value = null
  await refresh()
}

function initials(name: string): string {
  return name
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]!.toUpperCase())
    .join('')
}
</script>

<template>
  <ClientOnly>
    <div>
      <div class="border-b border-base-300/70 bg-base-100/65">
        <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <nav class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45" aria-label="Breadcrumb">
            <ul class="flex items-center gap-1 whitespace-nowrap">
              <li>
                <NuxtLink to="/" class="inline-flex items-center gap-1.5 transition-colors hover:text-primary">
                  <AppIcon name="activity" class="size-3.5" />Overview
                </NuxtLink>
              </li>
              <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
              <li><NuxtLink to="/manage/services" class="transition-colors hover:text-primary">Admin</NuxtLink></li>
              <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
              <li aria-current="page" class="font-medium text-base-content/70">Users</li>
            </ul>
          </nav>
        </div>
      </div>

      <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="users" class="size-5" />
            </span>
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">Users</h1>
                <span class="badge badge-soft badge-primary badge-sm">Admin</span>
              </div>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                Accounts are created from the shell with <code class="font-mono">downradar-user</code>.
                Here you change what they are, or switch them off.
              </p>
            </div>
          </div>
        </div>

        <AlertBox v-if="actionError" tone="error" title="Could not change this account" class="mt-5">
          {{ actionError }}
        </AlertBox>

        <section class="relative mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm" aria-label="Account filters">
          <div class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between sm:p-4">
            <label class="relative block min-w-0 flex-1">
              <span class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35">
                <AppIcon name="search" class="size-4" />
              </span>
              <input
                v-model="searchInput"
                type="search"
                class="input h-10 w-full pl-9 text-sm"
                placeholder="Search by name or email"
                aria-label="Search accounts"
                autocomplete="off"
              />
            </label>
            <div class="flex flex-wrap items-center gap-2">
              <button v-if="clearable" type="button" class="btn btn-text btn-sm h-10 gap-1.5 px-2.5 text-xs font-semibold text-primary" @click="clearList">
                <AppIcon name="x" class="size-3.5" />Clear
              </button>
              <span v-if="pending" class="loading loading-spinner loading-sm opacity-60" />
            </div>
          </div>
          <div class="border-t border-base-300/70 px-2 pt-1">
            <div class="tabs tabs-bordered detail-tabs w-full overflow-x-auto" role="tablist" aria-label="Filter by role">
              <button
                v-for="f in filters"
                :key="f.value"
                type="button"
                role="tab"
                class="tab gap-2 whitespace-nowrap"
                :class="filter === f.value ? 'tab-active' : ''"
                :aria-selected="filter === f.value"
                @click="filter = f.value"
              >
                {{ f.label }} <span class="tab-count-badge">{{ filterCounts[f.value] }}</span>
              </button>
            </div>
          </div>
        </section>

        <AlertBox v-if="error" tone="error" title="Could not load the accounts" class="mt-4">
          Try again in a moment.
        </AlertBox>

        <section class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm" aria-labelledby="users-table-title">
          <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5">
            <div class="min-w-0">
              <h2 id="users-table-title" class="text-sm font-bold tracking-tight">Accounts</h2>
              <p class="mt-0.5 text-[11px] text-base-content/45">Edit a role, disable an account, or remove it.</p>
            </div>
            <p class="text-xs font-medium text-base-content/45" aria-live="polite">
              <template v-if="pending && !allUsers.length">Loading accounts…</template>
              <template v-else>Showing {{ users.length }} of {{ allUsers.length }} accounts</template>
            </p>
          </div>

          <div v-if="pending && !allUsers.length" class="flex justify-center py-16">
            <span class="loading loading-spinner" />
          </div>

          <div v-else-if="!users.length" class="px-6 py-16 text-center">
            <span class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm">
              <AppIcon name="users" class="size-6" />
            </span>
            <h3 class="mt-4 text-base font-bold tracking-tight">
              <template v-if="search">No accounts match “{{ search }}”</template>
              <template v-else-if="filter !== 'all'">Nothing here for that role</template>
              <template v-else>No accounts yet</template>
            </h3>
            <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
              Try a different search or role.
            </p>
          </div>

          <div v-else class="overflow-x-auto">
            <table class="admin-table w-full text-left">
              <thead>
                <tr>
                  <th scope="col" class="min-w-[15rem]" :aria-sort="sortState('name')">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('name')">
                      Account <span class="sort-indicator" aria-hidden="true">{{ sortKey === 'name' ? (sortAsc ? '↑' : '↓') : '↕' }}</span>
                    </button>
                  </th>
                  <th scope="col" class="min-w-[7rem]" :aria-sort="sortState('role')">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('role')">
                      Role <span class="sort-indicator" aria-hidden="true">{{ sortKey === 'role' ? (sortAsc ? '↑' : '↓') : '↕' }}</span>
                    </button>
                  </th>
                  <th scope="col" class="hidden min-w-[5rem] sm:table-cell" :aria-sort="sortState('alerts')">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('alerts')">
                      Alerts <span class="sort-indicator" aria-hidden="true">{{ sortKey === 'alerts' ? (sortAsc ? '↑' : '↓') : '↕' }}</span>
                    </button>
                  </th>
                  <th scope="col" class="min-w-[6rem]" :aria-sort="sortState('status')">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('status')">
                      Status <span class="sort-indicator" aria-hidden="true">{{ sortKey === 'status' ? (sortAsc ? '↑' : '↓') : '↕' }}</span>
                    </button>
                  </th>
                  <th scope="col" class="w-[7rem] text-right">Actions</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-base-300/55">
                <tr v-for="u in paged" :key="u.id">
                  <td>
                    <div class="flex min-w-0 items-start gap-2">
                      <span class="grid size-8 shrink-0 place-items-center rounded-full bg-base-200 font-mono text-[11px] font-bold text-base-content/55">{{ initials(u.name) }}</span>
                      <div class="min-w-0">
                        <p class="font-semibold leading-snug text-base-content">
                          {{ u.name }}
                          <span v-if="u.verifiedAt" class="ml-0.5 text-success" role="img" aria-label="Email confirmed" title="Email confirmed">✓</span>
                          <span v-if="isMe(u)" class="badge badge-soft badge-secondary badge-xs ml-1">you</span>
                        </p>
                        <p class="mt-0.5 truncate text-[11px] text-base-content/40">{{ u.email }}</p>
                      </div>
                    </div>
                  </td>
                  <td><span class="badge badge-soft badge-xs capitalize" :class="roleClass(u.role)">{{ u.role }}</span></td>
                  <td class="hidden tabular-nums text-xs text-base-content/55 sm:table-cell">{{ u.alerts }}</td>
                  <td>
                    <span v-if="u.disabledAt" class="badge badge-soft badge-error badge-xs">disabled</span>
                    <span v-else class="badge badge-soft badge-success badge-xs">active</span>
                  </td>
                  <td>
                    <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
                      <UserActions
                        :user="u"
                        :me="isMe(u)"
                        @edit="editing = u"
                        @toggle="setDisabled(u, !u.disabledAt)"
                        @remove="removing = u"
                      />
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div v-if="sorted.length" class="flex flex-col gap-3 border-t border-base-300/70 px-4 py-3.5 text-xs text-base-content/45 sm:flex-row sm:items-center sm:justify-between sm:px-5">
            <p>Showing {{ firstRow }} to {{ lastRow }} of {{ sorted.length }}</p>
            <div v-if="pageCount > 1" class="flex items-center gap-1.5">
              <button type="button" class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100" :disabled="currentPage === 1" @click="page = currentPage - 1">Previous</button>
              <span class="inline-flex h-7 min-w-7 items-center justify-center rounded-lg bg-primary px-2 text-[11px] font-bold text-primary-content">{{ currentPage }} / {{ pageCount }}</span>
              <button type="button" class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100" :disabled="currentPage === pageCount" @click="page = currentPage + 1">Next</button>
            </div>
          </div>
        </section>

        <p class="mt-4 flex items-start gap-2 text-[11px] leading-relaxed text-base-content/40">
          <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0" />
          <span>Disabling keeps everything and can be undone. Deleting cannot: it removes the account and its alerts, while the services they added stay in the catalogue without an owner. Neither is offered for your own account here.</span>
        </p>
      </div>

      <UserEditor v-if="editing" :user="editing" @close="editing = null" @saved="onSaved" />

      <ConfirmDialog
        v-if="removing"
        heading="Delete account"
        :message="removalMessage(removing)"
        confirm-label="Delete"
        :busy="removeBusy"
        :error="removeError"
        @cancel="removing = null"
        @confirm="confirmRemove"
      />
    </div>
  </ClientOnly>
</template>
