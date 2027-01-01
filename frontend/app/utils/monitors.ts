// The cadences the API offers for monitors, oldest first. The label says minutes
// so the select and the list use the same vocabulary.
export const MONITOR_INTERVALS = [
  { seconds: 60, minutes: 1 },
  { seconds: 300, minutes: 5 },
  { seconds: 600, minutes: 10 },
  { seconds: 900, minutes: 15 },
  { seconds: 1800, minutes: 30 },
  { seconds: 3600, minutes: 60 },
  { seconds: 7200, minutes: 120 },
] as const

export function monitorIntervalLabel(seconds: number): string {
  const minutes = Math.round(seconds / 60)
  return `every ${minutes} min`
}

export function monitorIntervalOptionLabel(seconds: number): string {
  const minutes = Math.round(seconds / 60)
  return minutes === 1 ? '1 minute' : `${minutes} minutes`
}

export function monitorCheckCount(count: number): string {
  return `${count} check${count === 1 ? '' : 's'}`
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


const ALERT_CHANNEL_LABELS: Record<string, string> = {
  email: 'Email',
  push: 'Web Push',
  webhook: 'Webhook',
  telegram: 'Telegram',
  slack: 'Slack',
  discord: 'Discord',
  teams: 'Microsoft Teams',
  lark: 'Lark',
  ntfy: 'ntfy',
}

export function monitorAlertChannelLabel(channels?: string[] | null): string {
  const names = (channels ?? []).map((kind) => ALERT_CHANNEL_LABELS[kind] ?? kind)
  return names.length ? names.join(' + ') : 'Email'
}

export function monitorAlertStateText(state?: string | null): string {
  if (state === 'active') return 'On'
  if (state === 'paused') return 'Paused'
  return 'No alert'
}

// One line for the monitors list and the management page: Email alert · On,
// Email alert · Paused, or No alert.
export function monitorAlertLine(alert?: { state?: string | null; channels?: string[] | null } | null): string {
  if (!alert || !alert.state || alert.state === 'none') return 'No alert'
  return `${monitorAlertChannelLabel(alert.channels)} alert · ${monitorAlertStateText(alert.state)}`
}
