// The cadences the API offers for monitors, oldest first. The label says minutes
// so the select and the list use the same vocabulary.
export const MONITOR_INTERVALS = [
  { seconds: 900, minutes: 15 },
  { seconds: 1800, minutes: 30 },
  { seconds: 3600, minutes: 60 },
  { seconds: 7200, minutes: 120 },
] as const

// A monitor steps down to this cadence while its service is not operational.
// It is not offered in the normal interval picker.
export const MONITOR_ACTIVE_INTERVAL_SECONDS = 300

export function monitorIntervalLabel(seconds: number): string {
  const minutes = Math.round(seconds / 60)
  return `every ${minutes} min`
}

export function monitorIntervalOptionLabel(seconds: number): string {
  const minutes = Math.round(seconds / 60)
  return `${minutes} minutes`
}

export function monitorCheckCount(count: number): string {
  return `${count} check${count === 1 ? '' : 's'}`
}

export function monitorIssueCadence(): string {
  const minutes = Math.round(MONITOR_ACTIVE_INTERVAL_SECONDS / 60)
  return `every ${minutes} min while an issue is open`
}

// A monitor's name starts as the host of its first URL. Only an http(s) address
// with a host can fill it in.
export function monitorHostFromUrl(value: string): string {
  try {
    const parsed = new URL(value.trim())
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return ''
    return parsed.hostname
  } catch {
    return ''
  }
}
