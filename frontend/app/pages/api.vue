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
  { name: 'changedAt', type: 'string | null', desc: 'When the status last changed. Not the last check time.' },
  { name: 'components', type: 'number', desc: 'How many components the status page reports, or checks a monitor runs.' },
  { name: 'degradedComponents', type: 'number', desc: 'How many of those are not operational.' },
  { name: 'lastPolledAt', type: 'string | null', desc: 'When this service was last checked.' },
]

const statuses = [
  { value: 'ok', meaning: 'Fully operational' },
  { value: 'degraded', meaning: 'Slower or partially affected, still usable' },
  { value: 'partial', meaning: 'Some components are having an outage' },
  { value: 'major', meaning: 'Critical components are down' },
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

useSeoMeta({
  title: 'Public API',
  description:
    'A free, read-only JSON API and MCP server with the current status of every monitored service.',
})
</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <div class="rounded-box border border-base-300 bg-base-100 p-5 md:p-8">
      <h1 class="text-3xl font-bold tracking-tight">Public API</h1>
      <p class="mt-2 opacity-70">
        Free, read-only JSON endpoints and an MCP server with the current status
        of every monitored service. No key, no signup.
      </p>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Endpoints</h2>
        <div class="mt-3 mockup-code bg-base-300 text-base-content">
          <pre data-prefix="GET"><code>{{ base }}/api/v1/vendors</code></pre>
          <pre data-prefix="GET"><code>{{ base }}/api/v1/vendors/{slug}</code></pre>
          <pre data-prefix="GET"><code>{{ base }}/api/v1/changes</code></pre>
        </div>
        <p class="mt-3 text-sm opacity-70">
          The first returns every monitored service, around 25 KB for 71 services.
          The second returns one service with its generated summary, components,
          recent status changes and incidents. The summary is present only while
          there is something to explain, and carries the time it was written. A
          service whose polling is paused carries
          <code class="font-mono">paused: true</code>; its other fields are the
          last known state. The third returns the newest status changes across
          every service, newest first, with <code class="font-mono">?limit=</code>
          to ask for fewer than the fifty it gives, up to a hundred.
        </p>
        <p class="mt-3 text-sm opacity-70">
          A public user monitor appears in the same answers with
          <code class="font-mono">kind: "monitor"</code> and its owner's display
          name. Its <code class="font-mono">url</code> is the checked address,
          its components are the checks, and its status is whether they answered
          from where DownRadar runs. It is not an official status page.
        </p>
      </section>

      <section id="mcp" class="mt-8 scroll-mt-8">
        <h2 class="text-lg font-semibold">MCP server</h2>
        <p class="mt-3 text-sm opacity-70">
          Assistants that speak the Model Context Protocol can read the same
          catalogue through a read-only connector. Configure the client for
          Streamable HTTP with this address; the endpoint is stateless and answers
          with JSON.
        </p>
        <div class="mt-3 mockup-code bg-base-300 text-base-content">
          <pre data-prefix="POST"><code>{{ base }}/api/v1/mcp</code></pre>
        </div>
        <p class="mt-3 text-sm opacity-70">
          The connector offers four tools: <code class="font-mono">list_vendors</code>
          returns every service, <code class="font-mono">search_vendors</code> finds
          one by name, slug, region or current status, <code class="font-mono">get_vendor</code>
          reads a service with its generated summary, components and incidents, and
          <code class="font-mono">recent_changes</code> follows the public change
          feed. They read the same public data as the JSON endpoints and share the
          read rate limit below.
        </p>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Feeds</h2>
        <div class="mt-3 mockup-code bg-base-300 text-base-content">
          <pre data-prefix="GET"><code>{{ base }}/rss.xml</code></pre>
          <pre data-prefix="GET"><code>{{ base }}/rss.json</code></pre>
          <pre data-prefix="GET"><code>{{ base }}/{slug}/rss.xml</code></pre>
          <pre data-prefix="GET"><code>{{ base }}/{slug}/rss.json</code></pre>
        </div>
        <p class="mt-3 text-sm opacity-70">
          Every status change as a feed, in RSS or in JSON Feed: one for the whole
          site and one for each service, each carrying its newest changes. They need
          no account, nothing is subscribed to and nothing is stored, so a reader
          that follows one costs no more than a visit to the page it is about.
        </p>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Example</h2>
        <div class="mt-3 mockup-code bg-base-300 text-base-content">
          <pre data-prefix="$" class="prompt"><code>curl -s {{ base }}/api/v1/vendors</code></pre>
        </div>
        <pre class="mt-3 overflow-x-auto rounded-box border border-base-300 bg-base-100 p-4 text-xs leading-relaxed">{{ example }}</pre>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Fields</h2>
        <div class="mt-3 overflow-x-auto rounded-box border border-base-300 bg-base-100">
          <table class="table">
            <thead>
              <tr>
                <th>Field</th>
                <th>Type</th>
                <th>Description</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="f in fields" :key="f.name">
                <td class="font-mono text-sm">{{ f.name }}</td>
                <td class="text-sm opacity-70">{{ f.type }}</td>
                <td class="text-sm">{{ f.desc }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Status values</h2>
        <div class="mt-3 overflow-x-auto rounded-box border border-base-300 bg-base-100">
          <table class="table">
            <thead>
              <tr>
                <th>Value</th>
                <th>Meaning</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="s in statuses" :key="s.value">
                <td><StatusBadge :status="s.value" size="sm" /></td>
                <td class="text-sm">{{ s.meaning }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Rate limits</h2>
        <ul class="mt-3 list-disc list-inside space-y-1 text-sm opacity-80">
          <li>
            <strong>120 requests per minute per IP</strong>, with a burst of 30 per
            second. This is far more than a normal integration needs, and it
            exists to stop abuse rather than to meter usage.
          </li>
          <li>
            Exceeding it returns
            <code class="font-mono">429 Too Many Requests</code> with a small JSON
            body and a <code class="font-mono">Retry-After</code> header carrying
            the number of seconds until the window resets. The counters are fixed
            windows that expire on their own, so the client is allowed again
            automatically once the window ends. Responses also carry
            <code class="font-mono">RateLimit-Limit</code>,
            <code class="font-mono">RateLimit-Remaining</code> and
            <code class="font-mono">RateLimit-Reset</code>.
          </li>
          <li>
            The MCP endpoint uses the same read budget, counted for each caller IP
            even when it reaches the API through the site's own proxy.
          </li>
          <li>
            Because API responses are cacheable for a minute, caching on your side
            is the easiest way to stay well inside the limit.
          </li>
        </ul>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Caching and freshness</h2>
        <ul class="mt-3 list-disc list-inside space-y-1 text-sm opacity-80">
          <li>
            Responses carry
            <code class="font-mono">Cache-Control: public, max-age=60, stale-while-revalidate=300</code>,
            so caching for a minute is safe.
          </li>
          <li>
            Each service is polled every 5 minutes while healthy, and every minute
            while it is having problems. Data can therefore be up to 5 minutes old.
            A paused service is not polled at all, and its detail answer keeps the
            last known state with <code class="font-mono">paused: true</code>.
          </li>
          <li>
            <code class="font-mono">changedAt</code> is when the status last
            changed, which can be much older than
            <code class="font-mono">lastPolledAt</code>.
          </li>
        </ul>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Suggesting a service</h2>
        <p class="mt-3 text-sm opacity-80">
          If a service is missing, the website offers to suggest it. That form posts
          to <code class="font-mono">POST /api/v1/suggest</code> with
          <code class="font-mono">{ "name": "...", "url": "..." }</code>, where the
          url is optional. The suggestion is stored for review, not monitored right
          away, and a moderator publishes it later. It is rate limited much more
          tightly than the read endpoints.
        </p>
      </section>

      <section class="mt-8">
        <h2 class="text-lg font-semibold">Terms and privacy</h2>
        <p class="mt-3 text-sm opacity-80">
          Free to use, including commercially. Please cache rather than polling
          aggressively, and link back to
          <a :href="base" class="link">{{ base }}</a> where it makes sense. The data
          comes from each service's own status page, or from an owner-run HTTP
          check for a user monitor, so treat it as a convenience rather than a
          contract. Read the
          <NuxtLink to="/terms" class="link">Terms of Service</NuxtLink> and
          <NuxtLink to="/privacy" class="link">Privacy Policy</NuxtLink>.
        </p>
      </section>
    </div>
  </div>
</template>
