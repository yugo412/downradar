<script setup lang="ts">
import type { NuxtError } from '#app'

const props = defineProps<{ error: NuxtError }>()

useTheme()

const statusCode = computed(() => Number(props.error?.statusCode ?? 500))
const isNotFound = computed(() => statusCode.value === 404)

const heading = computed(() =>
  isNotFound.value ? 'That page is not here' : 'Something broke on our side',
)

// Only our own wording is rendered. Nuxt still serialises the error into the
// page payload, where production keeps the status message but replaces the
// message itself with "Server Error".
const detail = computed(() =>
  isNotFound.value
    ? 'The link may be out of date, or the service was removed. The status board lists everything that is monitored.'
    : 'This page could not be rendered. It is usually a hiccup, and trying again normally works.',
)

useSeoMeta({
  title: isNotFound.value ? 'Page not found' : 'Something went wrong',
  robots: 'noindex, nofollow',
})
</script>

<template>
  <div class="min-h-screen flex flex-col bg-base-200">
    <IconSprite />
    <header class="site-header sticky top-0 z-40">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <div class="navbar site-navbar">
          <div class="flex w-full items-center justify-between gap-4">
            <SiteBrand />
            <div class="flex items-center gap-1">
              <!-- The theme button is drawn by the browser, for the same reason it
                   is in the ClientOnly block of app.vue: the server cannot know
                   the visitor's saved theme. -->
              <ClientOnly>
                <ThemeToggle />
              </ClientOnly>
              <NuxtLink to="/" class="nav-link hidden sm:inline-flex">Home</NuxtLink>
            </div>
          </div>
        </div>
      </div>
    </header>

    <main class="flex-1">
      <div class="mx-auto max-w-xl px-4 py-16">
        <div class="card border border-base-300 bg-base-100 shadow-sm">
          <div class="card-body items-center p-6 text-center">
            <p class="text-5xl font-bold tracking-tight opacity-25">{{ statusCode }}</p>
            <h1 class="mt-3 text-xl font-semibold tracking-tight">{{ heading }}</h1>
            <p class="mt-2 text-sm opacity-70">{{ detail }}</p>

            <div class="mt-6 flex flex-wrap items-center justify-center gap-2">
              <NuxtLink to="/" class="btn btn-primary btn-sm">Go to the status board</NuxtLink>
              <button
                v-if="!isNotFound"
                type="button"
                class="btn btn-outline btn-sm border-base-300 bg-base-100"
                @click="clearError()"
              >
                Try again
              </button>
            </div>
          </div>
        </div>
      </div>
    </main>

    <AppFooter />
  </div>
</template>
