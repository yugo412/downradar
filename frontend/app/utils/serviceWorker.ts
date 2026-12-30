export interface ServiceWorkerLiveMessage {
  type: 'live-event'
  slug?: string
  resync?: boolean
}

// A service worker cannot hold the WebSocket itself. The open page that
// receives a live event forwards the affected slug so saved copies stop
// showing a pre-event status as current.
export function notifyServiceWorker(message: ServiceWorkerLiveMessage) {
  if (!import.meta.client || !('serviceWorker' in navigator)) return
  navigator.serviceWorker.controller?.postMessage(message)
}
