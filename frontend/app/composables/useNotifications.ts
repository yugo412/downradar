import type { FeedNotification } from '~/types/api'

type LiveStatus = 'idle' | 'connecting' | 'open' | 'closed'

interface NotificationFeedResponse {
  notifications: FeedNotification[]
  unread: number
}

// The socket that carries notification signals for the signed in account. One
// connection serves every page in the tab; a signal carries only a notice id or
// a sync hint, and the feed itself is always read over the authenticated API.
let socket: WebSocket | null = null
let liveActive = false
let everOpen = false
let retry = 0
let retryTimer: ReturnType<typeof setTimeout> | undefined
let helloTimeout: ReturnType<typeof setTimeout> | undefined
let watchdog: ReturnType<typeof setInterval> | undefined
let fallbackTimer: ReturnType<typeof setInterval> | undefined
let lastMessageAt = 0
let lastRefreshAt = 0
let pendingFeed: Promise<void> | null = null
let reloadQueued = false
let listening = false

const helloTimeoutMs = 6000
const silenceLimitMs = 70000
const fallbackIntervalMs = 30000
const focusRefreshMs = 5000

function notificationSocketURL() {
  const url = new URL('/live/notifications', window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return url.toString()
}

export function useNotifications() {
  const unread = useState<number>('notifications:unread', () => 0)
  const feed = useState<FeedNotification[]>('notifications:feed', () => [])
  const feedLoaded = useState<boolean>('notifications:feedLoaded', () => false)
  const feedLoading = useState<boolean>('notifications:feedLoading', () => false)
  const feedError = useState<string>('notifications:feedError', () => '')
  const liveStatus = useState<LiveStatus>('notifications:liveStatus', () => 'idle')

  const connected = computed(() => liveStatus.value === 'open')
  const unavailable = computed(() => liveStatus.value === 'closed')

  // The badge is the only thing on most pages that needs the count, so this is
  // deliberately a small request rather than loading the whole feed.
  async function loadUnread() {
    try {
      const res = await $fetch<{ unread: number }>('/api/v1/notifications/unread')
      unread.value = res.unread
    } catch {
      // A notification count is not worth an error banner on every page.
      unread.value = 0
    }
  }

  function setUnread(value: number) {
    unread.value = Math.max(0, value)
  }

  function reset() {
    unread.value = 0
    feed.value = []
    feedLoaded.value = false
    feedLoading.value = false
    feedError.value = ''
    lastRefreshAt = 0
  }

  // Read the authoritative feed and replace the shared copy. The API returns
  // newest first with the unread count, so a refresh adds missed notices,
  // updates read state and drops ones removed elsewhere without duplicating.
  async function loadFeed(options: { silent?: boolean } = {}) {
    if (!import.meta.client) return

    if (pendingFeed) {
      if (options.silent) reloadQueued = true
      return pendingFeed
    }

    feedLoading.value = true
    if (!options.silent) feedError.value = ''
    const run = (async () => {
      try {
        const res = await $fetch<NotificationFeedResponse>('/api/v1/notifications')
        feed.value = res.notifications
        unread.value = res.unread
        feedLoaded.value = true
        feedError.value = ''
        lastRefreshAt = Date.now()
      } catch (err) {
        if (!options.silent || !feedLoaded.value) {
          feedError.value = apiError(err, 'Could not load your notifications.')
        }
      } finally {
        feedLoading.value = false
      }
    })()
    pendingFeed = run
    try {
      await run
    } finally {
      pendingFeed = null
      if (reloadQueued) {
        reloadQueued = false
        void loadFeed({ silent: true })
      }
    }
  }

  // Called on a live signal, on reconnection and by the fallback timer. Once
  // the feed has been opened anywhere, the whole list is reconciled; otherwise
  // only the badge count is refreshed.
  async function refresh(options: { forceFeed?: boolean } = {}) {
    if (!import.meta.client) return
    if (options.forceFeed || feedLoaded.value) {
      await loadFeed({ silent: true })
      return
    }
    await loadUnread()
    lastRefreshAt = Date.now()
  }

  async function setRead(id: number, read: boolean) {
    const current = feed.value.find((item) => item.id === id)
    if (!current || Boolean(current.readAt) === read) return

    await $fetch(`/api/v1/notifications/${id}`, {
      method: 'PATCH',
      body: { read },
    })
    const now = new Date().toISOString()
    const wasUnread = !current.readAt
    feed.value = feed.value.map((item) =>
      item.id === id ? { ...item, readAt: read ? now : null } : item,
    )
    if (wasUnread && read) setUnread(unread.value - 1)
    if (!wasUnread && !read) setUnread(unread.value + 1)
    lastRefreshAt = Date.now()
  }

  async function remove(id: number) {
    const current = feed.value.find((item) => item.id === id)
    await $fetch(`/api/v1/notifications/${id}`, { method: 'DELETE' })
    feed.value = feed.value.filter((item) => item.id !== id)
    if (current && !current.readAt) setUnread(unread.value - 1)
    lastRefreshAt = Date.now()
  }

  async function markAllRead() {
    const res = await $fetch<{ updated: number }>('/api/v1/notifications/read', {
      method: 'POST',
    })
    const now = new Date().toISOString()
    feed.value = feed.value.map((item) => ({
      ...item,
      readAt: item.readAt ?? now,
    }))
    setUnread(0)
    lastRefreshAt = Date.now()
    return res.updated
  }

  async function clearAll() {
    const res = await $fetch<{ deleted: number }>('/api/v1/notifications', {
      method: 'DELETE',
    })
    feed.value = []
    setUnread(0)
    lastRefreshAt = Date.now()
    return res.deleted
  }

  function closeSocket() {
    clearTimeout(helloTimeout)
    const current = socket
    socket = null
    if (current && current.readyState !== WebSocket.CLOSED) current.close()
  }

  function scheduleReconnect() {
    if (!liveActive || retryTimer) return
    const wait = Math.min(30000, 1000 * 2 ** retry) + Math.random() * 750
    retry = Math.min(retry + 1, 5)
    retryTimer = setTimeout(() => {
      retryTimer = undefined
      openSocket()
    }, wait)
  }

  function markClosed() {
    if (socket) {
      const current = socket
      socket = null
      current.close()
    }
    if (!liveActive) return
    liveStatus.value = 'closed'
    scheduleReconnect()
  }

  function openSocket() {
    if (!import.meta.client || !liveActive) return
    if (socket && socket.readyState !== WebSocket.CLOSED) return

    retryTimer = undefined
    let next: WebSocket
    try {
      next = new WebSocket(notificationSocketURL())
    } catch {
      liveStatus.value = 'closed'
      scheduleReconnect()
      return
    }
    socket = next
    liveStatus.value = 'connecting'
    lastMessageAt = Date.now()

    next.addEventListener('open', () => {
      clearTimeout(helloTimeout)
      helloTimeout = setTimeout(() => {
        if (socket === next && liveStatus.value === 'connecting') markClosed()
      }, helloTimeoutMs)
    })

    next.addEventListener('message', (event) => {
      let payload: { type?: string }
      try {
        payload = JSON.parse(String(event.data)) as { type?: string }
      } catch {
        return
      }
      lastMessageAt = Date.now()

      if (payload.type === 'hello') {
        clearTimeout(helloTimeout)
        liveStatus.value = 'open'
        retry = 0
        if (everOpen) void refresh()
        everOpen = true
        return
      }
      if (payload.type === 'heartbeat') return
      if (
        payload.type === 'notification' ||
        payload.type === 'notifications' ||
        payload.type === 'resync'
      ) {
        const newest = payload as { type?: string; notificationId?: number }
        const known = newest.notificationId
          ? feed.value.some((item) => item.id === newest.notificationId)
          : false
        if (!known) void refresh()
      }
    })

    next.addEventListener('close', () => {
      if (socket !== next) return
      markClosed()
    })

    next.addEventListener('error', () => {
      next.close()
    })
  }

  function onVisible() {
    if (!import.meta.client || document.visibilityState !== 'visible' || !liveActive) return
    if (!socket) {
      clearTimeout(retryTimer)
      retryTimer = undefined
      retry = 0
      openSocket()
    }
    if (Date.now() - lastRefreshAt > focusRefreshMs) void refresh()
  }

  function startLive() {
    if (!import.meta.client) return
    if (liveActive) {
      if (!socket) openSocket()
      return
    }
    liveActive = true
    everOpen = false
    retry = 0
    openSocket()
    if (!fallbackTimer) {
      fallbackTimer = setInterval(() => {
        if (!liveActive || liveStatus.value === 'open') return
        if (document.visibilityState === 'hidden') return
        void refresh()
      }, fallbackIntervalMs)
    }
    if (!watchdog) {
      watchdog = setInterval(() => {
        if (liveStatus.value !== 'open') return
        if (Date.now() - lastMessageAt > silenceLimitMs) markClosed()
      }, 10000)
    }
    if (!listening) {
      listening = true
      document.addEventListener('visibilitychange', onVisible)
      window.addEventListener('focus', onVisible)
    }
  }

  function stopLive() {
    if (!import.meta.client) return
    liveActive = false
    clearTimeout(retryTimer)
    retryTimer = undefined
    clearTimeout(helloTimeout)
    clearInterval(fallbackTimer)
    fallbackTimer = undefined
    clearInterval(watchdog)
    watchdog = undefined
    if (listening) {
      listening = false
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('focus', onVisible)
    }
    closeSocket()
    liveStatus.value = 'idle'
    everOpen = false
    retry = 0
  }

  return {
    unread,
    feed,
    feedLoaded,
    feedLoading,
    feedError,
    liveStatus,
    connected,
    unavailable,
    loadUnread,
    loadFeed,
    refresh,
    setRead,
    remove,
    markAllRead,
    clearAll,
    startLive,
    stopLive,
    reset,
    setUnread,
  }
}
