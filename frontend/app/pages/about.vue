<script setup lang="ts">
const { githubRepo } = useRuntimeConfig().public

useSeoMeta({
  title: 'About',
  description:
    'What DownRadar does, where its status data comes from, and what a visitor can do with it.',
  ogTitle: 'About DownRadar',
  ogDescription:
    'Status read straight from official status pages and from HTTP checks their owners run, with alerts by email, chat, webhook and ntfy, and a free public API.',
  ogType: 'website',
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
            <li aria-current="page" class="font-medium text-base-content/70">About</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex min-w-0 items-start gap-3">
        <span
          class="grid size-11 shrink-0 place-items-center rounded-2xl bg-primary/10 text-primary"
        >
          <AppIcon name="info" class="size-5" />
        </span>
        <div class="min-w-0">
          <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
            About DownRadar
          </h1>
          <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
            One page showing the current status of popular services, read directly from each service's own
            status page and from HTTP checks their owners run.
          </p>
        </div>
      </div>

      <article class="mt-6 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6 lg:p-8">
        <div class="space-y-8 text-sm leading-relaxed text-base-content/60">
        <section>
          <h2 class="text-base font-bold tracking-tight text-base-content">Why it exists</h2>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Every service keeps a status page of its own, and they are all in different places with
            different wording: one says all systems operational, another says minor service outage, a
            third says nothing at all. When something feels slow, working out whether it is your
            connection or the service itself means opening them one by one.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            DownRadar reads those pages on a schedule instead. Each answer is turned into one of six
            states, so the whole catalogue can be compared at a glance, and each change is kept, so you
            can see when something went wrong and when it came back.
          </p>
        </section>

        <section class="border-t border-base-300/70 pt-8">
          <h2 class="text-base font-bold tracking-tight text-base-content">What you can do here</h2>
          <ul class="mt-3 list-disc space-y-3 pl-5 text-sm leading-relaxed text-base-content/60">
            <li>
              <strong class="font-semibold text-base-content">Look a service up.</strong> Search the list, narrow it by state, or put whatever is
              having problems at the top. Each service has a page of its own with its components, when
              its status last changed, its recent incidents, and a generated summary above them when
              there is something to explain.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Be told when it changes.</strong> The bell on a service page takes an address and
              mails you after a change settles, in either direction, so a recovery is announced as much
              as an outage. A vendor that flips back and forth gets one message for the state it ends in.
              An alert can cover status changes, new and resolved incidents, or both, and a status
              message carries the open incident as context when there is one. No account is needed for
              email. An account can also send the same alert to a webhook, Telegram, Slack, Discord,
              Teams, Lark or an ntfy topic, and every email carries a link that stops them.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Keep your alerts in one place.</strong> With an account, everything you follow is
              listed on one screen, where an alert can be paused, started again, or removed. An account
              also keeps more alerts than the single one a visitor without an account gets.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Keep up with what you follow.</strong> A signed in account has a bell in the header
              with an unread count. It lists the status changes and incidents delivered to at least one
              of your alert channels, and staff see operational notes there about polling and alert
              delivery. New notices appear in the bell and on the notifications page while the site is
              open, without a reload.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Take the data elsewhere.</strong> The
              <NuxtLink to="/api#api" class="font-medium text-primary hover:underline">public API</NuxtLink> serves the same status as read-only
              JSON, and an MCP server offers it to AI assistants. Both are free and need no key, and
              the JSON API is happy to be cached.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Install it as an app.</strong> DownRadar can be added to a home screen or desktop from
              the browser. The shell and public service pages you have opened stay available as saved copies offline, marked with when they were saved.
              Web Push notifications can be turned on for a browser without an account for a whole
              service, while a signed-in account can pick components and use multiple devices.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Suggest a service.</strong> If something you use is missing, the search box offers
              to send it in, and a person reviews it before it starts being monitored.
            </li>
            <li>
              <strong class="font-semibold text-base-content">Monitor a site yourself.</strong> A signed in account can check one or more URLs
              it is allowed to monitor, keep the page public or private, and follow the result with the
              same alerts. A public monitor is labelled as a user monitor, not an official status page.
            </li>
          </ul>
        </section>

        <section class="border-t border-base-300/70 pt-8">
          <h2 class="text-base font-bold tracking-tight text-base-content">Where the data comes from</h2>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            For a status page, straight from the source: each service's official status page and
            nothing else. There are no crowd-sourced reports and no user-submitted downtime, so a
            status here is what the service itself says rather than what a sample of its users is
            guessing.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            The short summary above a vendor's incidents is generated from that same stored state and
            labelled as generated, with the time it was written. It never replaces the official list of
            components and incidents underneath it.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Where a status page publishes its own overall status, DownRadar keeps that vendor-reported
            state and shows the component scope beside it, along with whether the vendor overall is
            stale or differs from the component states. Where a platform has no overall status, the
            overall status is calculated from the components: maintenance and unknown components do
            not count as outages, a single minority major component is capped at partial, and a major
            outage needs at least a quarter of rated components to be major or an open incident with
            major impact. A service with an include filter is calculated from the components it
            watches.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Daily status history is built from those recorded observations in UTC days. A component
            day's bar shows how much tracked time was in each status, and the service summary bar
            averages the active components equally so one long-degraded component does not colour
            the whole service. Today's bar stops at the time tracked so far. Gaps without a
            successful check are left untracked rather than credited as online, and older backfilled
            days are an observed approximation, not vendor-reported uptime or an SLA.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Polling can be paused for a service, such as while its source is being fixed. Its page
            then keeps the last known state and says that it may be out of date until staff resume it.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            That also sets the limit. A page that cannot be reached, or that words its status in a way we
            do not recognise, is shown as <StatusBadge status="unknown" size="sm" /> rather than as
            operational. A service that is slow to admit a problem is slow here too, so the data is never
            better than the page it came from, and DownRadar is a convenience rather than a contract.
          </p>
        </section>

        <section class="border-t border-base-300/70 pt-8">
          <h2 class="text-base font-bold tracking-tight text-base-content">Official pages and user monitors</h2>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Not every row comes from an official status page. Anyone with an account can run a monitor:
            the owner picks one or more URLs and the site records whether each one answers. That is a
            user monitor, not an official statement from the service, and it is labelled as one wherever
            it appears. A public monitor shows the owner's display name as attribution; a private
            monitor is visible only to its owner and staff.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            The two answer different questions. An official page says what the service reports about
            itself. A monitor says whether a URL answered from where DownRadar runs, which can fail
            because of the owner's site, the network in between, or the service itself. Neither is a
            guarantee of uptime, and a user monitor is never presented as the service's own word.
          </p>
        </section>

        <section class="border-t border-base-300/70 pt-8">
          <h2 class="text-base font-bold tracking-tight text-base-content">Who runs it</h2>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            A small independent project, not affiliated with any of the services it follows. Every name
            and trademark belongs to its respective owner.
          </p>
          <p v-if="githubRepo" class="mt-3 text-sm leading-relaxed text-base-content/60">
            The code is open, so anyone can read how a status is read or run a copy of it themselves:
            <a
              :href="`https://github.com/${githubRepo}`"
              target="_blank"
              rel="noopener noreferrer"
              class="font-medium text-primary hover:underline"
            >{{ githubRepo }}</a>.
          </p>
          <p class="mt-3 text-sm leading-relaxed text-base-content/60">
            Questions, corrections, or a status page we read wrongly?
            <NuxtLink to="/contact" class="font-medium text-primary hover:underline">Write in</NuxtLink> and it lands in the inbox the site is
            run from.
          </p>
        </section>
        </div>
      </article>
    </div>
  </div>
</template>
