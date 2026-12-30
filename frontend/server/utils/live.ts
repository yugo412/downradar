// The one socket API this relay needs. Keeping it local avoids reaching into
// crossws, which Nitro carries rather than the site.
interface LivePeer {
  send(data: string): unknown
  close(code?: number, reason?: string): unknown
}

// The site's own server holds one connection to the API's live feed and
// republishes it to the pages it serves. The API therefore carries one socket per
// web process rather than one per visitor, and a browser only ever talks to its
// own origin, which is what lets the same code work in development and behind
// Caddy in production.
//
// A page still receives exactly what the API sent, including its hello and
// heartbeats, so the page cannot mistake a live upstream for a dead one.
const peers = new Set<LivePeer>()
let upstream: WebSocket | null = null
let hello: string | null = null
let retryTimer: ReturnType<typeof setTimeout> | undefined
let retries = 0

function feedURL() {
  const url = new URL(useRuntimeConfig().apiBase as string)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  url.pathname = '/api/v1/live'
  url.search = ''
  return url.toString()
}

function broadcast(payload: string) {
  for (const peer of [...peers]) {
    try {
      peer.send(payload)
    } catch {
      peers.delete(peer)
    }
  }
}

function isHello(payload: string) {
  try {
    return (JSON.parse(payload) as { type?: string }).type === 'hello'
  } catch {
    return false
  }
}

function closePeers(code: number, reason: string) {
  for (const peer of [...peers]) {
    try {
      peer.close(code, reason)
    } catch {
      peers.delete(peer)
    }
  }
}

function scheduleConnect() {
  if (peers.size === 0 || retryTimer) return
  const wait = Math.min(30000, 1000 * 2 ** retries) + Math.random() * 750
  retries = Math.min(retries + 1, 5)
  retryTimer = setTimeout(() => {
    retryTimer = undefined
    connect()
  }, wait)
}

function connect() {
  if (upstream || peers.size === 0) return

  const socket = new WebSocket(feedURL())
  upstream = socket

  socket.addEventListener('open', () => {
    retries = 0
  })

  socket.addEventListener('message', (event) => {
    if (typeof event.data !== 'string') return
    // The API sends hello once, when the upstream socket opens. Every page
    // that joins later still needs one to trust the relay, so it is kept for
    // peers that attach while this upstream is open.
    if (isHello(event.data)) hello = event.data
    broadcast(event.data)
  })

  socket.addEventListener('close', () => {
    if (upstream !== socket) return
    upstream = null
    hello = null
    // The feed is gone, so the pages are told their connection ended. They show
    // the refresh control and reconnect on their own schedule.
    closePeers(1012, 'live feed closed')
    scheduleConnect()
  })

  socket.addEventListener('error', () => {
    // The close event that follows is where the retry is scheduled.
    socket.close()
  })
}

// One upstream stream per account rather than per page, so a signed in tab gets
// its notification signals over the same long lived connection. The cookie is
// read from the browser's upgrade request and forwarded to the API, which is
// the only place that decides who the session belongs to; the stream carries
// notice ids only, never content.
interface NotificationUpstream {
  abort(): void
  hello: string | null
}

const notificationUpstreams = new Map<string, Set<LivePeer>>()
const notificationStreams = new Map<string, NotificationUpstream>()

// The whole cookie header identifies the browser's session for grouping; the
// API still decides which account it belongs to, so the cookie name can be
// configured there without this relay having to know it.
function cookieKey(cookie: string) {
  return cookie.trim()
}

function closeNotificationUpstream(key: string) {
  const upstream = notificationStreams.get(key)
  if (!upstream) return
  notificationStreams.delete(key)
  try {
    upstream.abort()
  } catch {}
}

function readNotificationStream(key: string, cookie: string) {
  if (notificationStreams.has(key)) return

  const config = useRuntimeConfig()
  const controller = new AbortController()
  const entry: NotificationUpstream = { abort: () => controller.abort(), hello: null }
  notificationStreams.set(key, entry)

  void (async () => {
    let buffer = ''
    try {
      const response = await fetch(`${config.apiBase}/api/v1/notifications/stream`, {
        headers: {
          cookie,
          'x-internal-token': config.internalToken,
          accept: 'text/event-stream',
        },
        signal: controller.signal,
      })
      if (!response.ok || !response.body) throw new Error(`stream ${response.status}`)
      const reader = response.body.getReader()
      const decoder = new TextDecoder()
      for (;;) {
        const { value, done } = await reader.read()
        if (done) throw new Error('stream ended')
        buffer += decoder.decode(value, { stream: true })
        let index = buffer.indexOf('\n\n')
        while (index >= 0) {
          const frame = buffer.slice(0, index)
          buffer = buffer.slice(index + 2)
          index = buffer.indexOf('\n\n')
          for (const line of frame.split('\n')) {
            if (!line.startsWith('data:')) continue
            const payload = line.slice(5).trim()
            if (!payload) continue
            try {
              if ((JSON.parse(payload) as { type?: string }).type === 'hello') entry.hello = payload
            } catch {}
            const group = notificationUpstreams.get(key)
            if (!group) continue
            for (const peer of [...group]) {
              try {
                peer.send(payload)
              } catch {
                group.delete(peer)
              }
            }
          }
        }
      }
    } catch {
      // The upstream is gone (or the session was refused). Closing the pages
      // tells them to reconnect or fall back to polling rather than sit on a
      // silent stream.
      if (notificationStreams.get(key) === entry) {
        notificationStreams.delete(key)
        const group = notificationUpstreams.get(key)
        if (group) {
          for (const peer of [...group]) {
            try {
              peer.close(1012, 'notification stream closed')
            } catch {}
          }
          group.clear()
        }
      }
    } finally {
      if (notificationStreams.get(key) === entry) notificationStreams.delete(key)
    }
  })()
}

export function attachNotificationPeer(peer: LivePeer, cookie: string) {
  const key = cookieKey(cookie)
  if (!key) return false

  let group = notificationUpstreams.get(key)
  if (!group) {
    group = new Set()
    notificationUpstreams.set(key, group)
  }
  group.add(peer)
  const existing = notificationStreams.get(key)
  readNotificationStream(key, cookie)
  // A session can already have an open upstream from another tab or from the
  // page before a reload. That stream's hello has already passed, so replay it
  // to the new peer instead of making it wait for a message that will not come.
  if (existing?.hello) {
    try {
      peer.send(existing.hello)
    } catch {
      group.delete(peer)
      return false
    }
  }
  return true
}

export function detachNotificationPeer(peer: LivePeer, cookie: string) {
  const key = cookieKey(cookie)
  if (!key) return
  const group = notificationUpstreams.get(key)
  if (!group) return
  group.delete(peer)
  if (group.size > 0) return
  // The last page for this session left, so the upstream stream is not kept
  // open for nobody.
  const groupEmpty = group
  setTimeout(() => {
    if (notificationUpstreams.get(key) !== groupEmpty || groupEmpty.size > 0) return
    notificationUpstreams.delete(key)
    closeNotificationUpstream(key)
  }, 5000)
}

export function attachLivePeer(peer: LivePeer) {
  peers.add(peer)
  if (hello) {
    try {
      peer.send(hello)
    } catch {
      peers.delete(peer)
      return
    }
  }
  connect()
}

export function detachLivePeer(peer: LivePeer) {
  peers.delete(peer)
  if (peers.size > 0) return

  // The last page left, so the upstream socket is not kept open for nobody.
  if (retryTimer) {
    clearTimeout(retryTimer)
    retryTimer = undefined
  }
  retries = 0
  hello = null
  const socket = upstream
  upstream = null
  if (socket) socket.close()
}
