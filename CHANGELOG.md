# Changelog

All notable changes to DownRadar are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases use
semantic versioning.

## [Unreleased]

### Added

- Services keep an optional region beside their name and endpoint, shown on the
  service page and searchable in the directory, the admin list and MCP search.
- Signed-in accounts can create HTTP monitors for their own sites, with one or
  more URL checks, a schedule and a public or private page.
- Public monitors take alerts through the same channels as a vendor, and the
  owner of a private monitor can read and manage its alerts from its detail page.
- Staff see monitor rows in the services list with their kind and owner, and can
  pause, remove, restore or force delete one, hide a component and pin a public
  monitor.
- `/about`, `/privacy` and `/terms` describe user monitors, their attribution and
  the owner's responsibility.

## [0.9.0]

### Added

- Staff can hide a component from a vendor page without turning the row off,
  filter the list to the hidden ones, and show them again.
- An admin can pin a service that is drawing attention to the top of the board;
  the pin clears itself once the service is operational again.
- A component row on a vendor page opens its last sixty days as one bar per day,
  coloured by the worst state it was in that day.
- The first account registered on a fresh install is made the admin, so the site
  can be set up without the shell.
- VocalStack status pages, read from the JSON their page calls.
- The 2GIS platform status page, read from the JSON its page calls.
- Google Search, Google Workspace and Google Cloud status pages, read from their dashboards.
- Biznet Gio's status page, read from the JSON API its page calls.
- Meta business product status pages, read from the JSON their pages call.
- Microsoft Azure's status page, read from the region matrices and incident feed.

## [0.8.0]

### Added

- Hund.io status pages, read from the page itself.
- Instatus status pages, read from the API the page publishes.
- cState status pages, read from the JSON the page publishes.
- StatusIQ status pages, read from the page and the JSON API it calls.
- xAI status pages, read from the JSON their page calls.
- Microsoft Teams alerts, using Workflows webhooks.
- An Alert tab on vendor pages, showing the signed-in visitor's alert and the
  channels it arrives by.

### Changed

- Vendor pages split components, incidents, recent status and staff fetch logs
  into tabs, with relative timestamps and open incidents collapsed above them.
- The services, users and alerts lists use lifted tabs, with a count on every
  tab.
- Lifted tab bars keep their labels on one row on narrow screens, scrolling
  sideways instead of wrapping, and move the selected tab toward the middle so
  its neighbours stay in view.
- A service that no profile could match is paused after 20 failed detection attempts, and can be resumed or tried again from its row.
- ntfy messages carry the way to stop alerts as an action only, with the body ending on the change itself.
- A stop or pause link for a chat, channel or webhook now needs the owner signed in; an email link still works on its own.

## [0.7.0]

### Added

- Lark alerts, alongside email, webhook, Telegram, Slack and Discord.
- ntfy alerts, for push notifications without a chat account.
- Generated vendor summaries written from the official status data, refreshed
  only when the vendor state changes and shown above the open incidents.
- RSS and JSON Feed for status changes.
- Sign in by email link, GitHub and Google, plus linked provider management.
- Subscriber-managed services, including suggestions that become published
  after profile detection.
- Account deletion and its confirmation email.
- A read-only MCP server for the public catalogue.
- Generated Open Graph images for vendor pages.
- Privacy and terms pages.

### Changed

- Webhooks can use Standard Webhooks signatures or custom headers, and channel
  settings are sealed at rest.
- Alerts wait for a status change to settle; channels can be paused from their
  rows and the webhook panel is split into tabs.
- The status filter uses the daisyUI filter component, and the components table
  can be sorted by name, state or since.
- The first visit follows the system colour scheme, and theme changes use one
  view transition.
- Feed URLs and their copy button are joined, and staff can correct a service
  address from the edit screen.
- The README is more compact, and one-word confirmations no longer carry full
  stops.

### Fixed

- Read the status pages that the detect queue could not match.
- Leave a refusing status page alone until its retry window ends.
- Keep personal contact defaults out of the repository.
- Show the vendor logo and API page layout correctly.
- Update the Go modules and CI actions.

## [0.6.1] - 2026-10-19

### Fixed

- Pass image names through sudo in the deploy.

## [0.6.0] - 2026-10-19

### Added

- Docker-based deployment from CI.

## [0.5.0] - 2026-10-19

### Added

- Webhook alerts alongside email.
- Filters, sorting and paging for the alerts list.
- A Subscribed filter on the index.
- The names of down services in the index heading, coloured by status.
- The status filter and sort kept in the index URL.

### Changed

- The Unknown state has a background of its own.

## [0.4.0] - 2026-10-17

### Added

- Component-level alert subscriptions.
- HTML email templates for every message.
- An About page.
- A SolarWinds adapter and a directory for each adapter.
- Sorting, paging and an alerts column in the admin user list.
- A status filter on service lists and an updated-at sort.
- Paused alerts marked on the index.

### Changed

- Alerts are split into subscriptions and channels.
- Messages start with a capital letter.

## [0.3.0] - 2026-10-16

### Added

- Email alerts for vendor status changes.
- Self-service account creation with email confirmation.
- A Better Stack adapter, with vendor-specific profiles hidden.
- A contact form.
- Per-user alert limits.

## [0.2.0] - 2026-10-16

### Added

- OpenCode, Status.io, Sorry and ping adapters.
- An admin user list.
- A profile detection queue and a fetch log for staff.
- Custom 404 and 500 pages.
- Live relative times on the index.

### Changed

- The navigation collapses into a hamburger on narrow screens.
- The theme choice is kept out of cached pages.
- The Makefile targets are declared phony.

## [0.1.1] - 2026-10-16

### Fixed

- Release artifacts include the seed and user commands.

## [0.1.0] - 2026-10-16

### Added

- Initial public release: status aggregation from Statuspage, Slack, CronJob
  and FlashDuty.
- A database-backed vendor catalogue, accounts, private services and the public
  API.
- Deployment with systemd, Caddy and release symlinks, with CI building on tags.

### Fixed

- Guard page identity, keep raw payloads and cache rendered pages.
- Preserve search input keystrokes and the schedules.run logo.
