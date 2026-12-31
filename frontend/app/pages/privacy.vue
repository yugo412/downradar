<script setup lang="ts">
const updated = '31 December 2026, 04:00 UTC'

useSeoMeta({
  title: 'Privacy Policy',
  description:
    'What DownRadar collects, why it is needed, how it is kept, and the choices you have.',
})
</script>

<template>
  <LegalPage title="Privacy Policy" :updated="updated" icon="lock">
    <p>
      DownRadar is an independent status aggregator. This policy explains what
      information the site handles, why it is needed, and the choices you have.
    </p>

    <section>
      <h2 class="text-base font-bold tracking-tight text-base-content">What we collect</h2>
      <ul class="mt-3 list-disc space-y-2 pl-5">
        <li>
          <strong class="font-semibold text-base-content">Account details:</strong> your name, email address, password
          hash, whether the address is confirmed, your role, and the provider
          accounts linked to it, such as GitHub or Google.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Alert details:</strong> the address or webhook a message goes
          to, Telegram chat and bot details, Slack, Discord, Teams or Lark webhook
          URLs and signing secrets, ntfy topic URLs and access tokens, the vendor,
          components and event kinds you watch, pause state, and delivery attempts.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Notification details:</strong> the notices sent to your
          account, which account received each one, whether you have read it, and
          the incident title, status, impact and link shown on an alert notice.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Push devices:</strong> when you turn on Web Push
          notifications, the browser push endpoint, its encryption keys, a device
          label and user agent, and the last delivery attempt or error. These are
          tied to your account, or to the signed-out alert that browser is
          watching, and are never shown to other users. They are removed when you
          remove the device, when the push service reports it gone, or when the
          account is deleted.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Monitor details:</strong> the URLs a monitor owner adds, the owner account they
          belong to, the check results and history kept for them, and, for a public monitor, the
          display name shown as attribution.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Messages:</strong> the name, address, subject and message you
          send through the contact form.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Technical data:</strong> IP address, request path, time and
          browser information in server logs, used for rate limits, security and
          debugging.
        </li>
        <li>
          <strong class="font-semibold text-base-content">Usage data:</strong> the page you open, the page that referred
          you, and basic browser and device information, counted by a cookieless
          Umami instance at metrics.downradar.info. It is not used for advertising.
        </li>
      </ul>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Cookies</h2>
      <p class="mt-3">
        The site uses a session cookie to keep you signed in, short-lived state
        cookies while signing in with a provider, connecting one from your
        account, or connecting Slack or Discord, and a theme cookie that
        remembers your colour preference. There are no advertising or analytics
        cookies: page views are counted without one.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Offline cache</h2>
      <p class="mt-3">
        The site registers a service worker so it can be installed and opened like
        an app. For that, your browser keeps the site's static files and copies of
        public service pages you have opened in Cache Storage on your device. Those
        saved pages contain only public status data and are marked as saved copies
        with the time they were stored; they never include account, alert,
        notification, management, monitor, login or other signed-in content.
        Signing out does not clear the public copies because they hold no private
        information, and you can remove them at any time by clearing this site's
        data in your browser. When a page comes from a saved copy, the site says it
        may be out of date and checks for the current status when online. Web Push
        notifications are delivered through your browser's push service; the
        notification payload contains only the service name, status, event kind,
        incident snapshot when one applies and page or incident link, and no
        private account data.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">How it is used</h2>
      <ul class="mt-3 list-disc space-y-2 pl-5">
        <li>To create accounts, sign you in, and send confirmation or reset links.</li>
        <li>To run the monitors you create and show their results on the page you chose.</li>
        <li>To deliver the alerts you ask for to the channels you choose.</li>
        <li>To show in-site notifications for the alerts you follow, site-wide announcements, and operational notices to staff.</li>
        <li>To reply when you write through the contact form.</li>
        <li>To apply rate limits, prevent abuse, investigate failures and keep the site secure.</li>
      </ul>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Generated summaries</h2>
      <p class="mt-3">
        A vendor page may show a short summary above its official incidents. It
        is written from the same public status data the page shows, and the page
        labels it as generated with the time it was written. To draft it, that
        status data is sent to an AI provider. It contains vendor and component
        names and incident text from the public status page, not your account
        details, alert address or any other information about you.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Sharing</h2>
      <p class="mt-3">
        Data reaches the mail provider that sends the site's email, the AI
        provider that drafts generated summaries, and the infrastructure that
        hosts it. If you sign in with or connect GitHub or Google, those
        providers take part in that flow. If you add an alert channel, the
        address, webhook or topic you give is used to deliver through Telegram,
        Slack, Discord, Teams, Lark, an ntfy server or your own endpoint. If you
        enable Web Push, the notification travels through the push service your
        browser uses (for example Google, Mozilla or Apple), which receives the
        device endpoint and delivery metadata; the payload is encrypted for that
        device. Notification content and read state stay inside the site and are
        not sent to a third party. We do not sell or rent personal data, and we
        disclose it to anyone else only when the law requires it.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">How long it is kept</h2>
      <p class="mt-3">
        An account and the alerts attached to it are kept until you remove them
        or delete the account from
        <NuxtLink to="/account/profile" class="font-medium text-primary hover:underline">your profile</NuxtLink>.
        Deleting the account removes its alerts, channels, delivery records and
        notification recipient rows with it. A notice that was sent to other
        people stays without your copy. A monitor is kept while it exists; removing
        it takes it off the site and stops its checks, and staff can delete it for
        good with its history. Push devices stay until you remove them, the push
        service reports the endpoint as gone, or they are unused for 180 days;
        deleting your account removes them too. Server logs are kept for as long as
        they are useful for troubleshooting and security, then discarded. Copies
        in backups may take a little longer to disappear.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Your choices</h2>
      <p class="mt-3">
        You can change your name and address from
        <NuxtLink to="/account/profile" class="font-medium text-primary hover:underline">your profile</NuxtLink>,
        change the password from
        <NuxtLink to="/account/password" class="font-medium text-primary hover:underline">the password page</NuxtLink>,
        pause or remove alerts from
        <NuxtLink to="/alerts" class="font-medium text-primary hover:underline">the alerts page</NuxtLink>,
        remove push devices from any alert page's Web Push panel, and stop any
        alert from the link in one of its messages. You can delete your
        account for good from your profile page. A status page you added stays in
        the catalogue without your name attached; a public monitor keeps your
        display name as attribution until it is removed. To ask for a copy,
        correction or other help with your account data, write through the
        <NuxtLink to="/contact" class="font-medium text-primary hover:underline">contact form</NuxtLink>.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Security</h2>
      <p class="mt-3">
        Passwords are stored as hashes, session tokens are stored hashed, and
        channel secrets are shown masked and sealed at rest with the app key. No
        internet service can promise perfect security, but the site is built to
        keep these values out of pages and logs.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Children</h2>
      <p class="mt-3">
        The site is not directed at children under 13. Please do not create an
        account if you are under 13.
      </p>
    </section>

    <section class="border-t border-base-300/70 pt-8">
      <h2 class="text-base font-bold tracking-tight text-base-content">Changes</h2>
      <p class="mt-3">
        This policy may change as the site does. The date at the bottom of the
        page says when it last changed.
      </p>
    </section>
  </LegalPage>
</template>
