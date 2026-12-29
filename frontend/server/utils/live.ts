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
