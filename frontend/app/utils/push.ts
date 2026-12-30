// Browser Web Push helpers shared by the alert page and the device panel. A
// subscription is always created from a user click: browsers refuse permission
// prompts that were not asked for by a gesture.
export interface BrowserPushSubscription {
  endpoint: string
  p256dh: string
  auth: string
  label: string
  userAgent: string
}

function urlBase64ToUint8Array(base64: string) {
  const padding = '='.repeat((4 - (base64.length % 4)) % 4)
  const padded = (base64 + padding).replace(/-/g, '+').replace(/_/g, '/')
  const raw = atob(padded)
  const out = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

export function pushDeviceLabel() {
  const ua = navigator.userAgent
  const browser = /Edg\//.test(ua)
    ? 'Edge'
    : /OPR\//.test(ua)
      ? 'Opera'
      : /Vivaldi\//.test(ua)
        ? 'Vivaldi'
        : /Chrome\//.test(ua)
          ? 'Chrome'
          : /Firefox\//.test(ua)
            ? 'Firefox'
            : /Safari\//.test(ua)
              ? 'Safari'
              : 'Browser'
  const os = /Android/.test(ua)
    ? 'Android'
    : /iPhone|iPad|iPod/.test(ua)
      ? 'iOS'
      : /Windows/.test(ua)
        ? 'Windows'
        : /Mac OS X/.test(ua)
          ? 'macOS'
          : /Linux/.test(ua)
            ? 'Linux'
            : 'device'
  return `${browser} on ${os}`
}

export function pushSupported() {
  return (
    typeof window !== 'undefined' &&
    window.isSecureContext &&
    'serviceWorker' in navigator &&
    'PushManager' in window &&
    'Notification' in window
  )
}

export async function getCurrentPushSubscription(): Promise<BrowserPushSubscription | null> {
  if (!pushSupported()) return null
  try {
    const registration = await navigator.serviceWorker.getRegistration('/')
    const subscription = registration ? await registration.pushManager.getSubscription() : null
    if (!subscription) return null
    const raw = subscription.toJSON()
    const p256dh = raw.keys?.p256dh ?? ''
    const auth = raw.keys?.auth ?? ''
    if (!raw.endpoint || !p256dh || !auth) return null
    return {
      endpoint: raw.endpoint,
      p256dh,
      auth,
      label: pushDeviceLabel(),
      userAgent: navigator.userAgent,
    }
  } catch {
    return null
  }
}

export async function subscribePushDevice(publicKey: string): Promise<{
  ok: boolean
  error?: string
  permission?: NotificationPermission
  subscription?: BrowserPushSubscription
}> {
  if (!pushSupported()) {
    return { ok: false, error: 'This browser does not support Web Push notifications.' }
  }
  if (!publicKey) {
    return { ok: false, error: 'The site has no Web Push public key configured.' }
  }

  let granted = Notification.permission
  if (granted === 'default') granted = await Notification.requestPermission()
  if (granted !== 'granted') {
    return {
      ok: false,
      permission: granted,
      error:
        granted === 'denied'
          ? 'Notifications are blocked for this site. Allow them in your browser site settings, then try again.'
          : 'Notifications were not allowed.',
    }
  }

  const registration = await navigator.serviceWorker.ready
  let subscription = await registration.pushManager.getSubscription()
  if (!subscription) {
    subscription = await registration.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(publicKey),
    })
  }
  const raw = subscription.toJSON()
  const p256dh = raw.keys?.p256dh ?? ''
  const auth = raw.keys?.auth ?? ''
  if (!raw.endpoint || !p256dh || !auth) {
    return { ok: false, error: 'The browser did not return complete push subscription keys.' }
  }
  return {
    ok: true,
    permission: granted,
    subscription: {
      endpoint: raw.endpoint,
      p256dh,
      auth,
      label: pushDeviceLabel(),
      userAgent: navigator.userAgent,
    },
  }
}
