import type { StatusHistoryDay, StatusSeconds } from '~/types/api'

// Order from the bottom of a day stack to the top. Operational sits at the
// base, the more severe states stack above it, and untracked time stays as the
// muted track at the top.
export const STATUS_HISTORY_ORDER = [
  'ok',
  'maintenance',
  'unknown',
  'degraded',
  'partial',
  'major',
] as const

const STATUS_HISTORY_CLASS: Record<string, string> = {
  ok: 'u-ok',
  maintenance: 'u-maint',
  unknown: 'u-unknown',
  degraded: 'u-warn',
  partial: 'u-warn',
  major: 'u-bad',
  '': 'u-none',
  none: 'u-none',
}

export function statusHistoryClass(status: string): string {
  return STATUS_HISTORY_CLASS[status] ?? 'u-none'
}

export type StatusHistorySegment = {
  status: string
  percent: number
  approximate?: boolean
}

export function daySegments(day: StatusHistoryDay): StatusHistorySegment[] {
  if (day.approximate && day.trackedSeconds === 0 && day.worst) {
    return [{ status: day.worst, percent: 100, approximate: true }]
  }
  const total = day.daySeconds > 0 ? day.daySeconds : 86400
  const segments: StatusHistorySegment[] = []
  for (const status of STATUS_HISTORY_ORDER) {
    const seconds = day.seconds?.[status as keyof StatusSeconds] ?? 0
    if (seconds <= 0) continue
    segments.push({ status, percent: Math.min(100, (seconds / total) * 100) })
  }
  return segments
}

export type StatusHistoryLine = {
  status: string
  seconds: number
}

export function dayStatusLines(day: StatusHistoryDay): StatusHistoryLine[] {
  if (day.approximate && day.trackedSeconds === 0 && day.worst) {
    return [{ status: day.worst, seconds: day.daySeconds }]
  }
  return STATUS_HISTORY_ORDER.map((status) => ({
    status,
    seconds: day.seconds?.[status as keyof StatusSeconds] ?? 0,
  })).filter((line) => line.seconds > 0)
}

export function dayFullDateUTC(date: string): string {
  const parsed = new Date(`${date}T00:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return date
  return parsed.toLocaleDateString('en-GB', {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    timeZone: 'UTC',
  })
}

export function dayShortDateUTC(date: string): string {
  const parsed = new Date(`${date}T00:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return date
  return parsed.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    timeZone: 'UTC',
  })
}

export function dayHeadingUTC(day: StatusHistoryDay, today: string): string {
  if (today && day.date === today) return `Today · ${dayFullDateUTC(day.date)} · UTC`
  return `${dayFullDateUTC(day.date)} · UTC`
}

export function dayStatusSummary(day: StatusHistoryDay): string {
  const lines = dayStatusLines(day)
  if (!lines.length) return 'No data tracked'
  return lines
    .map((line) => `${formatSpanSeconds(line.seconds)} ${statusMeta(line.status).label.toLowerCase()}`)
    .join(' · ')
}

export function dayComponentCountsText(day: StatusHistoryDay): string {
  if (!day.componentCounts) return ''
  return STATUS_HISTORY_ORDER.map((status) => ({
    status,
    count: day.componentCounts?.[status as keyof NonNullable<StatusHistoryDay['componentCounts']>] ?? 0,
  }))
    .filter((item) => item.count > 0)
    .map((item) => `${item.count} ${statusMeta(item.status).label.toLowerCase()}`)
    .join(' · ')
}

export function dayAriaLabel(day: StatusHistoryDay, today: string): string {
  const heading =
    today && day.date === today
      ? `Today, ${dayFullDateUTC(day.date)}`
      : dayFullDateUTC(day.date)
  const parts = [heading]
  const lines = dayStatusLines(day)
  if (!lines.length) {
    parts.push('No data tracked')
  } else if (day.approximate && day.trackedSeconds === 0) {
    parts.push('By day worst state, approximate')
  } else {
    parts.push(
      lines
        .map(
          (line) =>
            `${formatSpanSeconds(line.seconds)} ${statusMeta(line.status).label.toLowerCase()}`,
        )
        .join(' · '),
    )
    parts.push(
      `Tracked ${formatSpanSeconds(day.trackedSeconds)} of 24h${day.complete ? '' : ' so far'}`,
    )
  }
  if (day.componentWeighted) {
    const counts = dayComponentCountsText(day)
    if (counts) parts.push(`Components: ${counts}`)
  }
  if (day.worst) parts.push(`Worst: ${statusMeta(day.worst).label}`)
  return parts.join(' · ')
}

export function stripAriaLabel(name: string, days: StatusHistoryDay[]): string {
  if (!days.length) return `Status history of ${name}: no history recorded yet`
  let tracked = 0
  let first = ''
  let last = ''
  for (const day of days) {
    if (day.trackedSeconds > 0 || (day.approximate && day.worst)) {
      tracked++
      if (!first) first = day.date
      last = day.date
    }
  }
  if (!tracked) return `Status history of ${name}: no history recorded yet`
  const range =
    first && last
      ? first === last
        ? dayFullDateUTC(first)
        : `${dayFullDateUTC(first)} to ${dayFullDateUTC(last)}`
      : ''
  return `Status history of ${name}, ${days.length} days UTC, ${tracked} tracked${range ? `, ${range}` : ''}`
}
