<script setup lang="ts">
const { siteName, githubRepo } = useRuntimeConfig().public
const year = new Date().getFullYear()

const productLinks = [
  { label: 'All services', to: '/all-services' },
  { label: 'Monitors', to: '/monitors' },
  { label: 'Groups', to: '/groups' },
  { label: 'Alerts', to: '/alerts' },
  { label: 'Status API', to: '/api' },
  { label: 'MCP server', to: '/api#mcp' },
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
          <p class="mt-4 max-w-xs text-xs leading-relaxed text-base-content/45">
            Status data comes from each service's official status page, plus HTTP checks run by
            DownRadar users. All names and trademarks belong to their respective owners.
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
          <h3 class="text-xs font-bold uppercase tracking-[0.14em] text-base-content/45">Company</h3>
          <ul class="mt-3 space-y-2.5">
            <li v-for="link in companyLinks" :key="link.to">
              <NuxtLink :to="link.to" class="footer-link">{{ link.label }}</NuxtLink>
            </li>
          </ul>
        </div>

        <div>
          <h3 class="text-xs font-bold uppercase tracking-[0.14em] text-base-content/45">Resources</h3>
          <ul class="mt-3 space-y-2.5">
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
            <li>
              <NuxtLink to="/api" class="footer-link">Public API</NuxtLink>
            </li>
          </ul>
        </div>
      </div>

      <div
        class="mt-10 flex flex-col gap-3 border-t border-base-300 pt-6 text-[11px] leading-relaxed text-base-content/40 sm:flex-row sm:items-center sm:justify-between"
      >
        <p>
          &copy; {{ year }} {{ siteName }}. Independent status aggregator &mdash; not affiliated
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
