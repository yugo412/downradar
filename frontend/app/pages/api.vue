<script setup lang="ts">
const { siteUrl } = useRuntimeConfig().public
const base = siteUrl.replace(/\/$/, '')

const fields = [
  { name: 'slug', type: 'string', desc: 'Stable identifier. Use it to build the vendor page URL.' },
  { name: 'name', type: 'string', desc: 'Display name of the service.' },
  { name: 'kind', type: 'string', desc: 'status_page for an official page, monitor for an owner-run HTTP check. Absent means status_page.' },
  { name: 'url', type: 'string', desc: "The service's official status page, or the checked URL for a monitor." },
  { name: 'ownerName', type: 'string', desc: "Display name of a public monitor's owner. Absent on a status page." },
  { name: 'pollIntervalSeconds', type: 'number', desc: 'Check cadence of a monitor. Absent on a status page.' },
  { name: 'category', type: 'string', desc: 'Optional grouping label, curated by hand.' },
  {
    name: 'region',
    type: 'string',
    desc: 'Optional display and search metadata: a region code, city, country or continent. Absent when the service is not regional.',
  },
  { name: 'logoUrl', type: 'string', desc: 'Optional logo. May be absent.' },
  { name: 'status', type: 'string', desc: 'One of the status values listed below.' },
  { name: 'statusSource', type: 'string', desc: 'derived when the overall status is calculated from the component distribution; vendor only as a fallback when a vendor page reports no components.' },
  { name: 'reportedStatus', type: 'string', desc: 'The overall status published by the vendor when the adapter has one, kept as comparison metadata.' },
  { name: 'derivedStatus', type: 'string', desc: 'The status calculated from the component distribution.' },
  { name: 'statusInconsistent', type: 'boolean', desc: 'True when the vendor reported status differs from the component-derived status.' },
  { name: 'statusStale', type: 'boolean', desc: 'True when the vendor overall was last updated more than 24 hours before the newest component change.' },
  { name: 'statusSourceUpdatedAt', type: 'string | null', desc: 'When the vendor last updated its overall status, when the source reports it.' },
  { name: 'scope', type: 'object', desc: 'Component scope: affected (degraded, partial or major components), total visible components, and the groups containing affected components.' },
  { name: 'changedAt', type: 'string | null', desc: 'When the status last changed. Not the last check time.' },
  { name: 'components', type: 'number', desc: 'How many components the status page reports, or checks a monitor runs.' },
  { name: 'degradedComponents', type: 'number', desc: 'How many of those are not operational, including maintenance and unknown.' },
  { name: 'lastPolledAt', type: 'string | null', desc: 'When this service was last checked.' },
]

const statuses = [
  { value: 'ok', meaning: 'Fully operational' },
  { value: 'degraded', meaning: 'At least half of rated components are degraded, partial or major' },
  { value: 'partial', meaning: 'At least half of rated components are in partial or major outage' },
  { value: 'major', meaning: 'At least half of rated components are in major outage' },
  { value: 'maintenance', meaning: 'Planned maintenance' },
  { value: 'unknown', meaning: 'No data, or vocabulary we do not recognise' },
]

const example = `{
  "count": 2,
  "vendors": [
    {
      "slug": "elastic",
      "name": "Elastic",
      "url": "https://status.elastic.co",
      "category": "observability",
      "logoUrl": "https://dka575ofm4ao0.cloudfront.net/pages-favicon_logos/original/862/favicon.ico",
      "status": "partial",
      "changedAt": "2026-10-15T10:45:06Z",
      "components": 548,
      "degradedComponents": 7,
      "lastPolledAt": "2026-10-15T11:31:04Z"
    },
    {
      "slug": "strava",
      "name": "Strava",
      "url": "https://status.strava.com",
      "category": "fitness",
      "logoUrl": "https://dka575ofm4ao0.cloudfront.net/pages-favicon_logos/original/8442/qdVJwxWnSKqnbylGekz0",
      "status": "ok",
      "changedAt": "2026-10-15T10:45:04Z",
      "components": 6,
      "degradedComponents": 0,
      "lastPolledAt": "2026-10-15T11:31:03Z"
    }
  ]
}`

type DocsTab = 'api' | 'mcp'

const tabs: { id: DocsTab; label: string; icon: string }[] = [
  { id: 'api', label: 'API', icon: 'code' },
  { id: 'mcp', label: 'MCP', icon: 'radio' },
]

const route = useRoute()
const router = useRouter()
const activeTab = ref<DocsTab>('api')

// The hash picks the tab, so #api and #mcp are deep links and reloads keep the
// same panel. No hash means the API tab, the first one.
function tabFromHash(hash: string): DocsTab {
  return hash.replace(/^#/, '').toLowerCase() === 'mcp' ? 'mcp' : 'api'
}

function syncFromLocation() {
  if (!import.meta.client) return
  activeTab.value = tabFromHash(window.location.hash)
}

function selectTab(id: DocsTab) {
  activeTab.value = id
  if (!import.meta.client) return
  const hash = `#${id}`
  if (route.hash === hash && window.location.hash === hash) return
  void router.push({ path: route.path, query: route.query, hash })
}

// The arrow keys, Home and End move between the two tabs, following the
// horizontal tab pattern.
function onTabKeydown(event: KeyboardEvent, index: number) {
  let next = -1
  if (event.key === 'ArrowRight') next = (index + 1) % tabs.length
  else if (event.key === 'ArrowLeft') next = (index - 1 + tabs.length) % tabs.length
  else if (event.key === 'Home') next = 0
  else if (event.key === 'End') next = tabs.length - 1
  if (next === -1) return

  event.preventDefault()
  const target = tabs[next]
  selectTab(target.id)
  nextTick(() => {
    document.getElementById(`docs-tab-${target.id}`)?.focus()
  })
}

watch(
  () => route.hash,
  (hash) => {
    if (!import.meta.client) return
    activeTab.value = tabFromHash(hash || window.location.hash)
  },
)

onMounted(() => {
  syncFromLocation()
  window.addEventListener('hashchange', syncFromLocation)
  window.addEventListener('popstate', syncFromLocation)
})

onBeforeUnmount(() => {
  window.removeEventListener('hashchange', syncFromLocation)
  window.removeEventListener('popstate', syncFromLocation)
})

useSeoMeta({
  title: 'Public API',
  description:
    'A free, read-only JSON API and MCP server with the current status of every monitored service.',
})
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
            <li aria-current="page" class="font-medium text-base-content/70">API documentation</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex min-w-0 items-start gap-3">
        <span
          class="grid size-11 shrink-0 place-items-center rounded-2xl bg-primary/10 text-primary"
        >
          <AppIcon name="code" class="size-5" />
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
              Public API
            </h1>
            <span class="badge badge-soft badge-success badge-sm">No key required</span>
          </div>
          <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
            Free, read-only JSON endpoints and an MCP server with the current status of every
            monitored service. No key, no signup.
          </p>
        </div>
      </div>

      <div class="mt-6">
        <div
          class="tabs tabs-bordered detail-tabs w-full overflow-x-auto"
          role="tablist"
          aria-label="API and MCP documentation"
        >
          <button
            v-for="(tab, index) in tabs"
            :id="`docs-tab-${tab.id}`"
            :key="tab.id"
            type="button"
            role="tab"
            class="tab gap-2 whitespace-nowrap"
            :class="{ 'tab-active': activeTab === tab.id }"
            :aria-selected="activeTab === tab.id"
            :aria-controls="`docs-panel-${tab.id}`"
            :tabindex="activeTab === tab.id ? 0 : -1"
            @click="selectTab(tab.id)"
            @keydown="onTabKeydown($event, index)"
          >
            <AppIcon :name="tab.icon" class="size-3.5" />
            {{ tab.label }}
            <span class="text-[11px] font-medium text-base-content/40">
              {{ tab.id === 'api' ? 'JSON' : 'Streamable HTTP' }}
            </span>
          </button>
        </div>
      </div>

      <section
        id="docs-panel-api"
        v-show="activeTab === 'api'"
        role="tabpanel"
        aria-labelledby="docs-tab-api"
        tabindex="0"
        class="mt-4 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6 lg:p-8"
      >
        <div class="space-y-8">
          <section aria-labelledby="endpoints-title">
            <h2 id="endpoints-title" class="text-base font-bold tracking-tight">Endpoints</h2>
            <div class="mt-3 space-y-2">
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/api/v1/vendors</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/api/v1/home</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/api/v1/vendors/{slug}</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/api/v1/vendors/{slug}/status-history</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/api/v1/changes</code>
              </div>
            </div>
            <p class="mt-4 text-sm leading-relaxed text-base-content/60">
              The home route returns the bounded first-page payload: aggregate counts, pinned
              services, one page of services with an issue and recent incident cards, with
              <code class="doc-code">?limit=</code> (default 12, up to 60) and
              <code class="doc-code">?offset=</code>. The vendors list returns every monitored
              service. The vendor detail route returns one service with its generated summary, components, recent status changes and
              incidents. The summary is present only while there is something to explain, and
              carries the time it was written. A service whose polling is paused carries
              <code class="doc-code">paused: true</code>; its other fields are the last known state.
              The status-history route returns observed, time-weighted daily segments for the
              service summary (component-weighted across its active visible components) and each
              visible component, in UTC days, with
              <code class="doc-code">?days=</code> (default 30, up to 60), an optional
              <code class="doc-code">?end=YYYY-MM-DD</code>, and an optional comma-separated
              <code class="doc-code">?sourceIds=</code> (or <code class="doc-code">?source_ids=</code>)
              that limits the component series to those source ids while the service series still
              covers every visible component; an empty value returns the service series alone. The
              changes route returns the newest
              status changes across every service, newest first, with
              <code class="doc-code">?limit=</code> to ask for fewer than the fifty it gives, up to a
              hundred.
            </p>
            <p class="mt-3 text-sm leading-relaxed text-base-content/60">
              <code class="doc-code">status</code> and <code class="doc-code">derivedStatus</code>
              come from the component distribution: maintenance and unknown components do not count
              as outages, and a level needs at least half of rated components at that severity or
              worse. A vendor overall is kept in <code class="doc-code">reportedStatus</code> as
              comparison metadata and never overrides the component result. Every service also
              carries <code class="doc-code">scope</code> with the affected and total visible
              components and affected groups.
            </p>
            <p class="mt-3 text-sm leading-relaxed text-base-content/60">
              A public user monitor appears in the same answers with
              <code class="doc-code">kind: "monitor"</code> and its owner's display name. Its
              <code class="doc-code">url</code> is the checked address, its components are the
              checks, and its status is whether they answered from where DownRadar runs. It is not
              an official status page.
            </p>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="feeds-title">
            <h2 id="feeds-title" class="text-base font-bold tracking-tight">Feeds</h2>
            <div class="mt-3 space-y-2">
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/rss.xml</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/rss.json</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/{slug}/rss.xml</code>
              </div>
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                <code class="break-all text-xs font-semibold">{{ base }}/{slug}/rss.json</code>
              </div>
            </div>
            <p class="mt-4 text-sm leading-relaxed text-base-content/60">
              Every status change as a feed, in RSS or in JSON Feed: one for the whole site and one
              for each service, each carrying its newest changes. They need no account, nothing is
              subscribed to and nothing is stored, so a reader that follows one costs no more than a
              visit to the page it is about.
            </p>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="example-title">
            <h2 id="example-title" class="text-base font-bold tracking-tight">Example</h2>
            <div class="code-block mt-3">
              <div class="code-block-head">
                <span>bash</span>
              </div>
              <pre><code>curl -s {{ base }}/api/v1/vendors</code></pre>
            </div>
            <div class="code-block mt-3">
              <div class="code-block-head">
                <span>Response</span>
                <span>200 OK · application/json</span>
              </div>
              <pre><code>{{ example }}</code></pre>
            </div>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="fields-title">
            <h2 id="fields-title" class="text-base font-bold tracking-tight">Fields</h2>
            <div class="mt-3 overflow-x-auto rounded-xl border border-base-300">
              <table class="docs-table">
                <thead>
                  <tr>
                    <th scope="col">Field</th>
                    <th scope="col">Type</th>
                    <th scope="col">Description</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="f in fields" :key="f.name">
                    <td class="font-mono text-xs font-semibold">{{ f.name }}</td>
                    <td class="text-xs text-base-content/55">{{ f.type }}</td>
                    <td class="text-xs leading-relaxed">{{ f.desc }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="statuses-title">
            <h2 id="statuses-title" class="text-base font-bold tracking-tight">Status values</h2>
            <div class="mt-3 overflow-x-auto rounded-xl border border-base-300">
              <table class="docs-table">
                <thead>
                  <tr>
                    <th scope="col">Value</th>
                    <th scope="col">Meaning</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="s in statuses" :key="s.value">
                    <td><StatusBadge :status="s.value" size="sm" /></td>
                    <td class="text-xs leading-relaxed">{{ s.meaning }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="rate-limits-title">
            <h2 id="rate-limits-title" class="text-base font-bold tracking-tight">Rate limits</h2>
            <ul class="mt-3 list-disc space-y-2 pl-5 text-sm leading-relaxed text-base-content/60">
              <li>
                <strong class="text-base-content">120 requests per minute per IP</strong>, with a
                burst of 30 per second. This is far more than a normal integration needs, and it
                exists to stop abuse rather than to meter usage.
              </li>
              <li>
                Exceeding it returns <code class="doc-code">429 Too Many Requests</code> with a
                small JSON body and a <code class="doc-code">Retry-After</code> header carrying the
                number of seconds until the window resets. The counters are fixed windows that
                expire on their own, so the client is allowed again automatically once the window
                ends. Responses also carry <code class="doc-code">RateLimit-Limit</code>,
                <code class="doc-code">RateLimit-Remaining</code> and
                <code class="doc-code">RateLimit-Reset</code>.
              </li>
              <li>
                The MCP endpoint uses the same read budget, counted for each caller IP even when it
                reaches the API through the site's own proxy.
              </li>
              <li>
                Because API responses are cacheable for a minute, caching on your side is the
                easiest way to stay well inside the limit.
              </li>
            </ul>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="caching-title">
            <h2 id="caching-title" class="text-base font-bold tracking-tight">
              Caching and freshness
            </h2>
            <ul class="mt-3 list-disc space-y-2 pl-5 text-sm leading-relaxed text-base-content/60">
              <li>
                Responses carry
                <code class="doc-code">Cache-Control: public, max-age=60, stale-while-revalidate=300</code>,
                so caching for a minute is safe.
              </li>
              <li>
                Each service is polled every 5 minutes while healthy, and every minute while it is
                having problems. Data can therefore be up to 5 minutes old. A paused service is not
                polled at all, and its detail answer keeps the last known state with
                <code class="doc-code">paused: true</code>.
              </li>
              <li>
                <code class="doc-code">changedAt</code> is when the status last changed, which can
                be much older than <code class="doc-code">lastPolledAt</code>.
              </li>
            </ul>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="suggesting-title">
            <h2 id="suggesting-title" class="text-base font-bold tracking-tight">
              Suggesting a service
            </h2>
            <p class="mt-3 text-sm leading-relaxed text-base-content/60">
              If a service is missing, the website offers to suggest it. That form posts to
              <code class="doc-code">POST /api/v1/suggest</code> with
              <code class="doc-code">{ "name": "...", "url": "..." }</code>, where the url is
              optional. The suggestion is stored for review, not monitored right away, and a
              moderator publishes it later. It is rate limited much more tightly than the read
              endpoints.
            </p>
          </section>

          <section class="border-t border-base-300/70 pt-8" aria-labelledby="terms-title">
            <h2 id="terms-title" class="text-base font-bold tracking-tight">Terms and privacy</h2>
            <p class="mt-3 text-sm leading-relaxed text-base-content/60">
              Free to use, including commercially. Please cache rather than polling aggressively,
              and link back to
              <a :href="base" class="font-medium text-primary hover:underline">{{ base }}</a> where
              it makes sense. The data comes from each service's own status page, or from an
              owner-run HTTP check for a user monitor, so treat it as a convenience rather than a
              contract. Read the
              <NuxtLink to="/terms" class="font-medium text-primary hover:underline">
                Terms of Service
              </NuxtLink>
              and
              <NuxtLink to="/privacy" class="font-medium text-primary hover:underline">
                Privacy Policy
              </NuxtLink>
              .
            </p>
          </section>
        </div>
      </section>

      <section
        id="docs-panel-mcp"
        v-show="activeTab === 'mcp'"
        role="tabpanel"
        aria-labelledby="docs-tab-mcp"
        tabindex="0"
        class="mt-4 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6 lg:p-8"
      >
        <section aria-labelledby="mcp-title">
          <div class="flex items-center gap-2.5">
            <span
              class="grid size-9 shrink-0 place-items-center rounded-xl bg-primary/10 text-primary"
            >
              <AppIcon name="radio" class="size-4" />
            </span>
            <h2 id="mcp-title" class="text-base font-bold tracking-tight">MCP server</h2>
          </div>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Assistants that speak the Model Context Protocol can read the same catalogue through a
            read-only connector. Configure the client for Streamable HTTP with this address; the
            endpoint is stateless and answers with JSON.
          </p>
          <div class="endpoint-row mt-4">
            <span class="badge badge-soft badge-primary badge-sm font-mono">POST</span>
            <code class="break-all text-xs font-semibold">{{ base }}/api/v1/mcp</code>
          </div>
          <p class="mt-4 text-sm leading-relaxed text-base-content/60">
            The connector offers four tools:
            <code class="doc-code">list_vendors</code> returns every service,
            <code class="doc-code">search_vendors</code> finds one by name, slug, region or current
            status, <code class="doc-code">get_vendor</code> reads a service with its generated
            summary, components and incidents, and
            <code class="doc-code">recent_changes</code> follows the public change feed. They read
            the same public data as the JSON endpoints and share the read rate limit in the API
            tab.
          </p>
          <p class="mt-4 rounded-xl border border-base-300/70 bg-base-200/35 p-3.5 text-xs leading-relaxed text-base-content/50">
            Read the
            <button
              type="button"
              class="font-medium text-primary hover:underline"
              @click="selectTab('api')"
            >
              API tab
            </button>
            for the shared rate limits, caching, fields and status values.
          </p>
        </section>
      </section>
    </div>
  </div>
</template>

