<script setup lang="ts">
const { siteName, githubRepo } = useRuntimeConfig().public
const year = new Date().getFullYear()

const productLinks = [
  { label: 'All services', to: '/services' },
  { label: 'Cloud groups', to: '/groups' },
  { label: 'Active incidents', to: '/#active-incidents' },
  { label: 'Incidents', to: '/#incidents' },
  { label: 'Status API', to: '/api' },
  { label: 'MCP server', to: '/api#mcp' },
]

const sourceLinks = [
  { label: 'Official status pages', to: '/services' },
  { label: 'User-run monitors', to: '/monitors' },
  { label: 'Groups', to: '/groups' },
  { label: 'Alerts', to: '/alerts' },
  { label: 'Notifications', to: '/notifications' },
]

const companyLinks = [
  { label: 'About', to: '/about' },
  { label: 'Contact', to: '/contact' },
  { label: 'Privacy', to: '/privacy' },
  { label: 'Terms', to: '/terms' },
]
</script>

<template>
  <footer class="footer-sheen border-t border-base-300">
    <div class="mx-auto max-w-7xl px-4 py-12 sm:px-6 lg:px-8">
      <div class="grid gap-10 md:grid-cols-2 lg:grid-cols-[1.6fr_1fr_1fr_1fr]">
        <div>
          <SiteBrand />
          <p class="mt-4 max-w-xs text-sm leading-relaxed text-base-content/50">
            Official status pages and user-run HTTP monitors, aggregated in one calm place.
            Know before your users do.
          </p>
          <p class="mt-5 flex items-center gap-2 text-xs text-base-content/40">
            <span class="live-dot" aria-hidden="true"></span>
            Status pages polled every 15 minutes
          </p>
        </div>

        <div>
          <h3 class="text-xs font-bold uppercase tracking-[0.14em] text-base-content/45">Product</h3>
          <ul class="mt-3 space-y-2.5">
            <li v-for="link in productLinks" :key="link.to">
              <NuxtLink :to="link.to" class="footer-link">{{ link.label }}</NuxtLink>
            </li>
          </ul>
        </div>

        <div>
          <h3 class="text-xs font-bold uppercase tracking-[0.14em] text-base-content/45">
            Data sources
          </h3>
          <ul class="mt-3 space-y-2.5">
            <li v-for="link in sourceLinks" :key="link.to">
              <NuxtLink :to="link.to" class="footer-link">{{ link.label }}</NuxtLink>
            </li>
          </ul>
        </div>

        <div>
          <h3 class="text-xs font-bold uppercase tracking-[0.14em] text-base-content/45">Company</h3>
          <ul class="mt-3 space-y-2.5">
            <li v-for="link in companyLinks" :key="link.to">
              <NuxtLink :to="link.to" class="footer-link">{{ link.label }}</NuxtLink>
            </li>
            <li>
              <a href="/sitemap.xml" class="footer-link">Sitemap</a>
            </li>
            <li v-if="githubRepo">
              <a
                :href="`https://github.com/${githubRepo}`"
                target="_blank"
                rel="noopener noreferrer"
                class="footer-link inline-flex items-center gap-1"
              >
                GitHub
              </a>
            </li>
          </ul>
        </div>
      </div>

      <div
        class="mt-10 flex flex-col gap-3 border-t border-base-300 pt-6 text-[11px] leading-relaxed text-base-content/40 sm:flex-row sm:items-center sm:justify-between"
      >
        <p>
          &copy; {{ year }} {{ siteName }}. Independent status aggregator, not affiliated
          with any service listed.
        </p>
        <p class="inline-flex items-center gap-1.5">
          <AppIcon name="shield" class="size-3.5" />
          Read-only checks. We never touch your infrastructure.
        </p>
      </div>
    </div>
  </footer>
</template>
