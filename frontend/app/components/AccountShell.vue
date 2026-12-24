<script setup lang="ts">
// The frame every account settings page shares, as in the reviewed preview: a
// breadcrumb over the page, one heading, the account tabs and the signed in
// address. The pages put the settings cards and their sidebar in the slot.
type Tab = 'profile' | 'password' | 'logins'

const props = defineProps<{ current: Tab; label: string }>()

const { user } = useAuth()

const tabs: { key: Tab; label: string; short: string; icon: string; to: string }[] = [
  { key: 'profile', label: 'Profile', short: 'Profile', icon: 'users', to: '/account/profile' },
  { key: 'password', label: 'Password', short: 'Password', icon: 'lock', to: '/account/password' },
  {
    key: 'logins',
    label: 'Linked logins',
    short: 'Logins',
    icon: 'link',
    to: '/account/logins',
  },
]

const roleLabel = computed(() => {
  if (user.value?.role === 'admin') return 'Admin'
  if (user.value?.role === 'moderator') return 'Moderator'
  return 'Subscriber'
})

const roleBadge = computed(() =>
  user.value?.role === 'subscriber' ? 'badge-info' : 'badge-secondary',
)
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
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li><span class="text-base-content/55">Account</span></li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li aria-current="page" class="font-medium text-base-content/70">{{ props.label }}</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pb-16 pt-7 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="flex min-w-0 items-start gap-3">
          <span
            class="grid size-11 shrink-0 place-items-center rounded-2xl bg-primary/10 text-primary"
          >
            <AppIcon name="shield" class="size-5" />
          </span>
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                Account settings
              </h1>
              <ClientOnly>
                <span class="badge badge-soft badge-sm" :class="roleBadge">{{ roleLabel }}</span>
              </ClientOnly>
            </div>
            <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
              Manage your profile, password and the accounts you use to sign in to DownRadar.
            </p>
          </div>
        </div>
        <ClientOnly>
          <p
            v-if="user"
            class="hidden shrink-0 items-center gap-2 text-[11px] text-base-content/40 sm:flex"
          >
            <span class="size-1.5 rounded-full bg-success" />
            Signed in as {{ user.email }}
          </p>
        </ClientOnly>
      </div>

      <nav
        class="mt-5 grid grid-cols-3 gap-1 rounded-xl border border-base-300/75 bg-base-100 p-1 shadow-sm sm:inline-flex sm:grid-cols-none"
        aria-label="Account settings"
      >
        <NuxtLink
          v-for="tab in tabs"
          :key="tab.key"
          :to="tab.to"
          :aria-current="props.current === tab.key ? 'page' : undefined"
          class="inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 py-2 text-xs font-semibold transition-colors"
          :class="
            props.current === tab.key
              ? 'bg-primary/10 text-primary'
              : 'text-base-content/55 hover:bg-base-200 hover:text-base-content'
          "
        >
          <AppIcon :name="tab.icon" class="size-3.5" />
          <span class="sm:hidden">{{ tab.short }}</span>
          <span class="hidden sm:inline">{{ tab.label }}</span>
        </NuxtLink>
      </nav>

      <slot />
    </div>
  </div>
</template>
