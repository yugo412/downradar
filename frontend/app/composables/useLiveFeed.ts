import type { Vendor } from '~/types/api'

// The event a page receives. `vendor` is the public list row the pollers just
// stored, which is enough to replace one card without asking for the catalogue.
export interface LiveEvent {
  type: string
  slug?: string
  statusChanged?: boolean
  vendor?: Vendor
  heartbeatSeconds?: number
}

type LiveListener = (event: LiveEvent) => void

interface LiveState {
  status: 'idle' | 'connecting' | 'open' | 'closed'
  lastMessageAt: number
}

// One socket serves every page in the tab, so a navigation does not cost a new
// handshake and the browser keeps a single connection to the site.
const listeners = new Set<LiveListener>()
let socket: WebSocket | null = null
let retry = 0
let retryTimer: ReturnType<typeof setTimeout> | undefined
let helloTimeout: ReturnType<typeof setTimeout> | undefined
let watchdog: ReturnType<typeof setInterval> | undefined
let activePages = 0
let everOpen = false
let idleTimer: ReturnType<typeof setTimeout> | undefined

// The API answers a socket with hello, and every heartbeat after it. A socket
// that has not said hello is still connecting, which is not the same as a feed
// that works, and a page shows its refresh control for the latter.
const helloTimeoutMs = 6000
const silenceLimitMs = 70000

function liveURL() {
  const url = new URL('/live', window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return url.toString()
}

function emit(event: LiveEvent) {
  for (const listener of [...listeners]) {
    try {
      listener(event)
    } catch {
      // A page that fails to apply an event must not stop the others.
    }
  }
}

export function useLiveFeed(listener: LiveListener) {
  const state = useState<LiveState>('live:feed', () => ({
    status: 'idle',
    lastMessageAt: 0,
  }))
  const connected = computed(() => state.value.status === 'open')
  const unavailable = computed(() => state.value.status === 'closed')

  function closeSocket() {
    clearTimeout(helloTimeout)
    const current = socket
    socket = null
    if (current && current.readyState !== WebSocket.CLOSED) current.close()
  }

  function scheduleReconnect() {
    if (activePages <= 0 || retryTimer) return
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
    if (activePages <= 0) return
    state.value.status = 'closed'
    scheduleReconnect()
  }

  function openSocket() {
    if (!import.meta.client || activePages <= 0) return
    if (socket && socket.readyState !== WebSocket.CLOSED) return

    retryTimer = undefined
    let next: WebSocket
    try {
      next = new WebSocket(liveURL())
    } catch {
      // A browser that will not open a socket keeps the refresh control.
      state.value.status = 'closed'
      scheduleReconnect()
      return
    }
    socket = next
    state.value.status = 'connecting'

    next.addEventListener('open', () => {
      clearTimeout(helloTimeout)
      // The API sends hello as soon as it accepts, so a connection that stays
      // silent is one that reached a proxy but not the feed.
      helloTimeout = setTimeout(() => {
        if (socket === next && state.value.status === 'connecting') markClosed()
      }, helloTimeoutMs)
    })

    next.addEventListener('message', (event) => {
      let payload: LiveEvent
      try {
        payload = JSON.parse(String(event.data)) as LiveEvent
      } catch {
        return
      }
      state.value.lastMessageAt = Date.now()

      if (payload.type === 'hello') {
        clearTimeout(helloTimeout)
        state.value.status = 'open'
        retry = 0
        // Events written while the socket was down were missed, so the page
        // reads its data again. The first connection needs nothing: the page
        // was rendered from the same data a moment ago.
        if (everOpen) {
          emit({ type: 'resync' })
          notifyServiceWorker({ type: 'live-event', resync: true })
        }
        everOpen = true
        return
      }
      if (payload.type === 'heartbeat') return
      if (payload.type === 'vendor' && payload.slug) {
        notifyServiceWorker({ type: 'live-event', slug: payload.slug })
      }
      emit(payload)
    })

    next.addEventListener('close', () => {
      if (socket !== next) return
      markClosed()
    })

    next.addEventListener('error', () => {
      // The close event that follows is where the reconnect is scheduled.
      next.close()
    })
  }

  function startWatchdog() {
    if (watchdog) return
    watchdog = setInterval(() => {
      if (state.value.status !== 'open') return
      if (Date.now() - state.value.lastMessageAt > silenceLimitMs) markClosed()
    }, 10000)
  }

  function stop() {
    activePages = Math.max(0, activePages - 1)
    if (activePages > 0) return

    listeners.delete(listener)
    // A navigation replaces the page that was listening, so the socket is kept
    // for a moment rather than torn down and opened again for the next page.
    clearTimeout(idleTimer)
    idleTimer = setTimeout(() => {
      if (activePages > 0) return
      clearTimeout(retryTimer)
      retryTimer = undefined
      retry = 0
      clearInterval(watchdog)
      watchdog = undefined
      closeSocket()
      state.value.status = 'idle'
    }, 5000)
  }

  function onVisible() {
    if (!import.meta.client || document.visibilityState !== 'visible') return
    if (activePages <= 0 || socket) return
    clearTimeout(retryTimer)
    retryTimer = undefined
    retry = 0
    openSocket()
  }

  function connect() {
    if (!import.meta.client) return
    activePages++
    clearTimeout(idleTimer)
    idleTimer = undefined
    listeners.add(listener)
    startWatchdog()
    document.addEventListener('visibilitychange', onVisible)
    openSocket()
  }

  function disconnect() {
    if (!import.meta.client) return
    document.removeEventListener('visibilitychange', onVisible)
    stop()
  }

  onMounted(connect)
  onBeforeUnmount(disconnect)

  return { state, connected, unavailable }
}
