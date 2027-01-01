// The reference time is a parameter so a caller with a ticking clock can pass
// its own, which is what makes a rendered value move.
export function timeAgo(iso?: string | null, now: number = Date.now()): string {
  if (!iso) return 'unknown'
  const then = new Date(iso).getTime()
  if (Number.isNaN(then)) return 'unknown'

  const seconds = Math.max(0, Math.floor((now - then) / 1000))
  if (seconds < 60) return `${seconds}s ago`

  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}m ago`

  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h ago`

  const days = Math.floor(hours / 24)
  if (days < 30) return `${days}d ago`

  // Past a month the age is still a span rather than a date. Weeks run until
  // six of them, and from day 45 the span is counted in months, then years.
  if (days < 45) return `${Math.round(days / 7)}w ago`
  if (days < 365) return `${Math.max(1, Math.floor(days / 30))}mo ago`
  return `${Math.floor(days / 365)}y ago`
}

// The same difference written out, for a place that has room for the words.
export function timeAgoLong(iso?: string | null, now: number = Date.now()): string {
  if (!iso) return 'unknown'
  const then = new Date(iso).getTime()
  if (Number.isNaN(then)) return 'unknown'

  const seconds = Math.max(0, Math.floor((now - then) / 1000))
  if (seconds < 60) return 'just now'

  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} minute${minutes === 1 ? '' : 's'} ago`

  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours} hour${hours === 1 ? '' : 's'} ago`

  const days = Math.floor(hours / 24)
  if (days < 30) return `${days} day${days === 1 ? '' : 's'} ago`

  // The same ladder as the short form, in words.
  if (days < 45) {
    const weeks = Math.round(days / 7)
    return `${weeks} week${weeks === 1 ? '' : 's'} ago`
  }
  if (days < 365) {
    const months = Math.max(1, Math.floor(days / 30))
    return `${months} month${months === 1 ? '' : 's'} ago`
  }
  const years = Math.floor(days / 365)
  return `${years} year${years === 1 ? '' : 's'} ago`
}

// The same clock read forwards, for something that has not happened yet.
export function timeUntil(iso?: string | null, now: number = Date.now()): string {
  if (!iso) return 'unknown'
  const at = new Date(iso).getTime()
  if (Number.isNaN(at)) return 'unknown'

  const seconds = Math.max(0, Math.floor((at - now) / 1000))
  if (seconds < 60) return `in ${seconds}s`

  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `in ${minutes}m`

  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `in ${hours}h`

  return `in ${Math.floor(hours / 24)}d`
}

// An absolute time in the zone it is shown in, with that zone beside it. The
// default is UTC, which is what the server-rendered page and the feeds use. The
// browser passes the zone it detects after the page has hydrated.
export function formatDate(iso?: string | null, timeZone = 'UTC'): string {
  if (!iso) return 'unknown'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return 'unknown'

  const utc = d.toISOString().replace('T', ' ').slice(0, 16) + ' UTC'
  if (!timeZone || timeZone === 'UTC' || timeZone === 'Etc/UTC') return utc

  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
      timeZoneName: 'shortOffset',
    }).formatToParts(d)
    const value = (type: string) => parts.find((part) => part.type === type)?.value ?? ''
    const year = value('year')
    const month = value('month')
    const day = value('day')
    const hour = value('hour')
    const minute = value('minute')
    if (!year || !month || !day || !hour || !minute) return utc
    const zone = value('timeZoneName') || timeZone
    return `${year}-${month}-${day} ${hour}:${minute} ${zone === 'GMT+0' ? 'UTC' : zone}`
  } catch {
    return utc
  }
}

const SEVERITY: Record<string, number> = {
  major: 5,
  partial: 4,
  degraded: 3,
  unknown: 2,
  maintenance: 1,
  ok: 0,
}

export function severity(status: string): number {
  return SEVERITY[status] ?? 0
}

export function isHealthy(status: string): boolean {
  return status === 'ok' || status === 'maintenance'
}

// A cloud region is carried at the end of a service name in parentheses, such
// as "AWS N. Virginia (us-east-1)". The code is shown on its own in small mono
// type beside the name; a name without one is just a service.
export function regionCode(name: string): string {
  const match = name.match(/\(([^()]+)\)\s*$/)
  return match?.[1]?.trim() ?? ''
}

// The same name with the region code taken off, for the places that show the
// code in its own column or chip.
export function nameWithoutRegion(name: string): string {
  return name.replace(/\s*\([^()]+\)\s*$/, '').trim()
}

// Some services carry their region in the name, while others carry it only in
// the checked status page address, such as Alibaba's ?region=eu-west-3. The
// stored region is the answer when it is set; the older places stay as a
// fallback so a row that has not been split yet still shows its code.
export function serviceRegionCode(service: {
  name: string
  region?: string | null
  url?: string | null
}): string {
  const stored = service.region?.trim()
  if (stored) return stored
  const named = regionCode(service.name)
  if (named) return named
  if (!service.url) return ''
  try {
    return new URL(service.url).searchParams.get('region') ?? ''
  } catch {
    return ''
  }
}

// The name that belongs beside the region. A name without a stored region
// keeps the older behaviour and loses the bracketed tail it used to show as a
// region; a stored one only strips a tail that repeats it.
export function serviceDisplayName(service: {
  name: string
  region?: string | null
}): string {
  const tail = regionCode(service.name)
  if (!tail) return service.name
  const stored = service.region?.trim().toLowerCase()
  // A name without a stored region keeps the older behaviour: any bracketed
  // tail was the region. A stored region only strips a tail that repeats it.
  if (!stored || tail.toLowerCase() === stored) return nameWithoutRegion(service.name)
  return service.name
}

// The name as one line, with the region beside it. Meta titles and other places
// that cannot draw a separate chip use this; the pages that can show the region
// on its own use serviceDisplayName and serviceRegionCode instead.
export function serviceFullName(service: {
  name: string
  region?: string | null
  url?: string | null
}): string {
  const name = serviceDisplayName(service)
  const region = serviceRegionCode(service)
  return region ? `${name} (${region})` : name
}

// The words and the colours a health status is shown with. They live here so the
// status badge, the filter rows built out of it and the colour a name is written
// in cannot drift apart. `cls` fills a badge, and is FlyonUI's class except for
// unknown, which has a rule of its own in main.css; `ink` is the same state as a
// text colour, for places that have no badge to fill.
const STATUS_META: Record<string, { label: string; cls: string; ink: string }> = {
  ok: { label: 'Operational', cls: 'badge-success', ink: 'text-success' },
  maintenance: { label: 'Maintenance', cls: 'badge-info', ink: 'text-info' },
  degraded: { label: 'Degraded', cls: 'badge-warning', ink: 'text-warning' },
  partial: { label: 'Partial outage', cls: 'badge-warning', ink: 'text-warning' },
  major: { label: 'Major outage', cls: 'badge-error', ink: 'text-error' },
  unknown: { label: 'Unknown', cls: 'badge-unknown', ink: 'text-base-content/60' },
}

export function statusMeta(status: string): { label: string; cls: string; ink: string } {
  return STATUS_META[status] ?? STATUS_META.unknown!
}

interface StatusEvidence {
  status: string
  statusSource?: string
  derivedStatus?: string
  statusInconsistent?: boolean
  statusStale?: boolean
  statusSourceUpdatedAt?: string | null
  scope?: { affected: number; total: number; groups?: string[] }
}

// The readable scope of an outage, such as "2 of 15 components (Washify)" or
// "all 15 components operational". Empty when the source reports no components.
export function statusScopeLabel(vendor: StatusEvidence, includeGroups = true): string {
  const scope = vendor.scope
  if (!scope || !scope.total) return ''
  if (!scope.affected) {
    return scope.total === 1 ? '1 component operational' : `all ${scope.total} components operational`
  }
  const groups = includeGroups && scope.groups?.length ? ` (${scope.groups.join(', ')})` : ''
  return `${scope.affected} of ${scope.total} component${scope.total === 1 ? '' : 's'}${groups}`
}

export function statusBadgeDetail(vendor: StatusEvidence): string {
  const parts: string[] = []
  const scope = statusScopeLabel(vendor, false)
  if (scope) parts.push(scope)
  if (vendor.statusSource === 'vendor') parts.push('vendor-reported')
  return parts.join(' · ')
}

// A plain sentence for the detail page when a vendor overall disagrees with
// the components or has not been updated with them.
export function statusEvidenceNote(vendor: StatusEvidence): string {
  const parts: string[] = []
  if (vendor.statusInconsistent) {
    const derived = vendor.derivedStatus
      ? statusMeta(vendor.derivedStatus).label.toLowerCase()
      : 'a different state'
    parts.push(
      `Vendor reports ${statusMeta(vendor.status).label.toLowerCase()}, while its components suggest ${derived}.`,
    )
  }
  if (vendor.statusStale && vendor.statusSourceUpdatedAt) {
    parts.push(`The vendor overall was last updated ${formatDate(vendor.statusSourceUpdatedAt)}.`)
  }
  return parts.join(' ')
}

// How strongly a non-ok row deserves attention: problems the components
// corroborate come before a stale or inconsistent vendor overall.
export function statusAttentionRank(vendor: StatusEvidence): number {
  let rank = severity(vendor.status) * 1000
  if (vendor.statusInconsistent) rank -= 200
  if (vendor.statusStale) rank -= 100
  const scope = vendor.scope
  if (scope && scope.total > 0) {
    rank += Math.round((scope.affected / scope.total) * 100)
  }
  return rank
}

// Incident statuses arrive as a provider's own word or as an adapter's stored
// token such as in_progress. They are shown beside the active-incident count
// and in the timeline, where a visitor needs a readable phrase rather than the
// stored value.
const INCIDENT_STATUS_LABELS: Record<string, string> = {
  in_progress: 'In progress',
  inprogress: 'In progress',
  ongoing: 'Ongoing',
  investigating: 'Investigating',
  identified: 'Identified',
  monitoring: 'Monitoring',
  scheduled: 'Scheduled',
  resolved: 'Resolved',
  completed: 'Completed',
  finished: 'Completed',
  canceled: 'Canceled',
  cancelled: 'Canceled',
  maintenance: 'Maintenance',
  postmortem: 'Postmortem',
}

export function incidentStatusLabel(status?: string | null): string {
  const raw = (status ?? '').trim()
  if (!raw) return ''
  const key = raw.toLowerCase().replace(/[\s-]+/g, '_')
  const known = INCIDENT_STATUS_LABELS[key]
  if (known) return known
  const words = raw.replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').trim().toLowerCase()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : ''
}

export function incidentImpactLabel(impact?: string | null): string {
  const raw = (impact ?? '').trim()
  if (!raw) return ''
  const words = raw.replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').trim().toLowerCase()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : ''
}

// The readable summary of what an alert covers, appended to the watched target
// on the alerts list. A status-only selection keeps the old wording without a
// suffix; incident events add the summary beside what is watched.
export function alertEventSummary(eventKinds?: string[] | null): string {
  const kinds = eventKinds && eventKinds.length ? eventKinds : ['status']
  const hasStatus = kinds.includes('status')
  const hasIncidents = kinds.includes('incident_opened') || kinds.includes('incident_resolved')
  const hasUpdates = kinds.includes('incident_updated')
  if (hasStatus && hasIncidents && hasUpdates) return 'Status + Incidents + Updates'
  if (hasStatus && hasIncidents) return 'Status + Incidents'
  if (hasStatus && hasUpdates) return 'Status + Incident updates'
  if (hasStatus) return ''
  if (hasIncidents && hasUpdates) return 'Incidents + Updates'
  if (hasIncidents) return 'Incidents only'
  if (hasUpdates) return 'Incident updates only'
  return ''
}

export function alertHasIncidentUpdates(eventKinds?: string[] | null): boolean {
  return (eventKinds ?? []).includes('incident_updated')
}

export function alertHasIncidentEvents(eventKinds?: string[] | null): boolean {
  const kinds = eventKinds ?? []
  return (
    kinds.includes('incident_opened') ||
    kinds.includes('incident_resolved') ||
    kinds.includes('incident_updated')
  )
}

// The states a page can name. Kept beside the words they are shown with, so a URL
// naming one the app does not know is dropped rather than left as a picked filter
// with nothing under it.
export const HEALTH_STATES = Object.keys(STATUS_META)

export interface StatusCount {
  status: string
  count: number
}

// The states a list can be filtered by, each with how many of its rows are in
// that state, worst first. A state that is already picked is kept even at zero,
// so it cannot vanish from under the click that is about to unpick it.
export function statusCounts<T>(
  items: T[],
  statusOf: (item: T) => string,
  picked: string[] = [],
): StatusCount[] {
  const counts = new Map<string, number>()
  for (const item of items) {
    const status = statusOf(item)
    counts.set(status, (counts.get(status) ?? 0) + 1)
  }
  for (const status of picked) {
    if (!counts.has(status)) counts.set(status, 0)
  }

  return [...counts.entries()]
    .map(([status, count]) => ({ status, count }))
    .sort((a, b) => severity(b.status) - severity(a.status) || a.status.localeCompare(b.status))
}

// A span of observed seconds in the compact style the history bars use:
// 45m, 1h 20m, 23h. A day slot is never more than 24h.
export function formatSpanSeconds(seconds: number): string {
  const total = Math.max(0, Math.round(seconds))
  if (total < 60) return `${total}s`
  const minutes = Math.floor(total / 60)
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  const rest = minutes % 60
  if (!rest) return `${hours}h`
  return `${hours}h ${rest}m`
}
