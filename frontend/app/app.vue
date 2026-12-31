<script setup lang="ts">
const { siteName, siteUrl, umamiWebsiteId, umamiDomain } = useRuntimeConfig().public
const { user } = useAuth()
const { online, stale: savedCopy } = usePwa()

const siteHost = siteUrl.replace(/^https?:\/\//, '').replace(/\/$/, '')

// Every page starts with the site card. A vendor page replaces it with the
// vendor's own, while the pages that are not a vendor keep one shared image.
defineOgImage(
  'Card.takumi',
  {
    eyebrow: 'Official status pages, aggregated',
    name: siteName,
    description:
      'Know when the services you rely on go down, from official status pages and user-run HTTP monitors.',
    address: siteHost,
  },
  { alt: `${siteName}, official status pages and user monitors` },
)

const route = useRoute()

// Search engines treat the index's filter variants as separate pages unless the
// clean address says which one to keep. The canonical is built from the site's
// own address rather than this request, so it is absolute and never carries the
// query string.
const canonical = computed(() => {
  const path = route.path === '/' ? '/' : route.path.replace(/\/+$/, '')
  return `${siteUrl.replace(/\/+$/, '')}${path}`
})

useHead(() => ({
  link: [{ rel: 'canonical', href: canonical.value }],
  // Self-hosted Umami is added only where a site id is configured, so a local
  // dev page does not report to the live dashboard.
  script: umamiWebsiteId
    ? [
        {
          src: `https://${umamiDomain}/script.js`,
          defer: true,
          'data-website-id': umamiWebsiteId,
        },
      ]
    : [],
}))

useTheme()

const resending = ref(false)
const resent = ref(false)

// The banner above every page, for a signed in visitor whose address has not
// been confirmed. Nothing is blocked until it is: the link may have gone astray,
// and being unable to do anything until an email arrives would be worse.
async function resend() {
  resending.value = true
  resent.value = false

  try {
    await $fetch('/api/v1/auth/verify/resend', { method: 'POST' })
    resent.value = true
  } catch {
    // Nothing to say: the banner is not the place for an error, and the button
    // is the same click again.
  } finally {
    resending.value = false
  }
}
</script>

<template>
  <div class="min-h-screen flex flex-col bg-base-200">
    <IconSprite />
    <AppNavbar />

    <ClientOnly>
      <div
        v-if="!online && !savedCopy"
        class="border-b border-warning/40 bg-warning/10"
        role="status"
      >
        <div class="mx-auto flex max-w-7xl items-center gap-2 px-4 py-2 text-sm sm:px-6 lg:px-8">
          <AppIcon name="alert-triangle" class="size-4 shrink-0 text-warn-strong" />
          <span>You are offline. Pages you have not opened while online are unavailable until the connection returns.</span>
        </div>
      </div>
    </ClientOnly>

    <ClientOnly>
      <div
        v-if="user && !user.verifiedAt"
        class="border-b border-warning/40 bg-warning/10"
      >
        <div class="mx-auto flex max-w-7xl flex-wrap items-center gap-2 px-4 py-2 text-sm sm:px-6 lg:px-8">
          <span>Your email address is not confirmed yet. Check your inbox for the link.</span>
          <button
            type="button"
            class="link inline-flex items-center gap-1"
            :disabled="resending"
            @click="resend"
          >
            <span v-if="resending" class="loading loading-spinner loading-xs" />
            Send it again
          </button>
          <span v-if="resent" class="text-success">Sent</span>
        </div>
      </div>
    </ClientOnly>

    <main class="flex-1">
      <NuxtPage />
    </main>

    <AppFooter />

    <ClientOnly>
      <AppToast />
    </ClientOnly>
  </div>
</template>
