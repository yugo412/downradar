<script setup lang="ts">
const updated = '30 December 2026, 08:00 UTC'

useSeoMeta({
  title: 'Terms of Service',
  description:
    'The terms for using DownRadar, its status data, accounts, alerts and public API.',
})
</script>

<template>
  <LegalPage title="Terms of Service" :updated="updated" icon="shield">
    <p>
      These terms govern your use of DownRadar. By using the site, you agree to
      them. If you do not agree, please do not use the site.
    </p>

    <section>
      <h2 class="text-base font-bold tracking-tight text-base-content">The service</h2>
      <p class="mt-3">
        DownRadar gathers status information published by other services and
        presents it in one place. It is not affiliated with those services, and
        their names and trademarks belong to their owners. Status data can be
        delayed, incomplete or wrong, so it is a convenience rather than a
        guarantee. A generated summary is written from that data by an AI
        provider; it can be wrong too, and the official list underneath it is the
        record.
      </p>
      <p class="mt-3">
        The site can be installed as an app and keep a saved copy of public pages
        you have opened so they remain readable offline. A page shown from a saved
        copy is marked with when it was saved and may not reflect the current
        status; the site checks for a newer copy when you are online.
      </p>
      <p class="mt-3">
        The site is provided as it is and may change, pause or stop at any time.
      </p>
      <p class="mt-3">
        Some pages are user monitors rather than official status pages. A monitor
        records whether a URL its owner chose answered from where DownRadar runs;
        it is labelled as a user monitor and is not the service's own statement.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Accounts</h2>
      <p class="mt-3">
        Give accurate information, keep your password and sign-in links to
        yourself, and take responsibility for activity under your account. We may
        suspend or remove an account that breaks these terms or puts the site or
        other people at risk.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">User monitors</h2>
      <p class="mt-3">
        You may create monitors only for sites you own or are authorised to check.
        Do not point a monitor at private or internal systems that belong to
        someone else, and do not use one to probe, overload or work around another
        site's access controls. The URLs, the schedule and the visibility you
        choose are your responsibility, and so is what you do with the results.
      </p>
      <p class="mt-3">
        A monitor is not a guarantee of uptime, and its results are only as good as
        the network between DownRadar and the URL. Staff may pause or remove a
        monitor that abuses the service, strains another site, or breaks these
        terms, and may delete a removed monitor for good with its history.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Alerts and notifications</h2>
      <p class="mt-3">
        Alert delivery depends on email providers, webhooks, Telegram, Slack,
        Discord, Teams, Lark, ntfy and the networks between them, so it is not guaranteed.
        Do not rely on DownRadar for emergencies, safety-critical work or anything
        where a missed message could cause harm. You are responsible for the
        endpoints, topics and secrets you configure.
      </p>
      <p class="mt-3">
        An alert can cover status changes, incident opened and incident resolved,
        and, while in beta, incident updates. Incident events are vendor-level and
        only offered for a status page whose source publishes incident history.
        Incident updates are off by default and may be coalesced into fewer
        messages.
      </p>
      <p class="mt-3">
        In-site notifications appear only in the account feed while you are signed
        in, and the page and the bell in the header update while the site is open,
        falling back to a refresh or periodic check when the live connection is
        unavailable. They are not a separate delivery channel and do not replace an
        alert. They follow an alert once at least one of its channels delivers, so
        a paused or failed channel does not create one by itself. Staff see
        operational notices about polling and alert delivery, and can send a
        site-wide announcement to every registered account.
      </p>
      <p class="mt-3">
        Web Push notifications are delivered through your browser's push service
        and depend on that service, your device settings and the browser. A
        notification can be delayed, dropped or expire, and turning a device off
        stops only that device.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Acceptable use</h2>
      <ul class="mt-3 list-disc space-y-2 pl-5">
        <li>Do not use the site for unlawful, abusive or fraudulent activity.</li>
        <li>Do not try to break into accounts, probe or bypass access controls.</li>
        <li>Do not disrupt the site, overload it, or evade its rate limits.</li>
        <li>Do not use alerts or the contact form to send spam or harassment.</li>
      </ul>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Content and ownership</h2>
      <p class="mt-3">
        The site's design, code and written content belong to DownRadar or the
        people who provided them. Status data belongs to the service that
        published it. A monitor's URLs and check results belong to its owner,
        who is responsible for them. You may use the public API, feeds and MCP
        server as offered; they do not transfer ownership of the data.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Third-party services</h2>
      <p class="mt-3">
        Links and integrations with GitHub, Google, Telegram, Slack, Discord,
        Teams, Lark, ntfy and other services are governed by those services' own terms
        and privacy policies. DownRadar does not control them.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Disclaimer</h2>
      <p class="mt-3">
        To the fullest extent permitted by law, the site is provided without
        warranties of any kind, including accuracy, availability and fitness for a
        particular purpose.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Limitation of liability</h2>
      <p class="mt-3">
        To the fullest extent permitted by law, DownRadar is not liable for
        indirect, incidental or consequential loss, or for loss of data, profits
        or business, arising from use of the site or reliance on its status data.
        Nothing here excludes liability that cannot be excluded by law.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Changes</h2>
      <p class="mt-3">
        These terms may change as the site does. The date at the bottom of the
        page says when they last changed. Continuing to use the site after a
        change means you accept the updated terms.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Contact</h2>
      <p class="mt-3">
        Questions about these terms can go through the
        <NuxtLink to="/contact" class="font-medium text-primary hover:underline">contact form</NuxtLink>.
      </p>
    </section>
  </LegalPage>
</template>
