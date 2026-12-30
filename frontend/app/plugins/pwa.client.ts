// Registers the service worker after the app boots and exposes the state the
// page needs: whether the browser is offline, and whether this HTML was served
// from the worker's stale-while-revalidate copy.
export default defineNuxtPlugin(() => {
  const { online, stale, cachedAt } = usePwa()

  // Wait until the app has hydrated before changing state the rendered tree
  // reads: a cached response has an extra meta marker that the server render
  // did not have, and changing a ref before hydration would look like a
  // mismatch.
  onNuxtReady(() => {
    const marker = document.querySelector('meta[name="dr-sw-cache"]')
    const markerAt = document.querySelector('meta[name="dr-sw-cached-at"]')
    if (marker?.getAttribute('content') === 'stale') {
      stale.value = true
      cachedAt.value = markerAt?.getAttribute('content') ?? ''
    }

    online.value = navigator.onLine
    window.addEventListener('online', () => {
      online.value = true
    })
    window.addEventListener('offline', () => {
      online.value = false
    })

    // Development uses HMR and unhashed module URLs, which a cache-first worker
    // would fight; the built app is the one that ships a service worker.
    if (import.meta.dev || !('serviceWorker' in navigator)) return

    const hadController = Boolean(navigator.serviceWorker.controller)
    // A first install claims this tab too, but that is not a new deploy. Skip
    // that first claim and reload once for every later controller change, so an
    // open tab does not keep running old chunks against the new worker.
    let ignoreFirstClaim = !hadController
    let reloading = false

    navigator.serviceWorker.addEventListener('controllerchange', () => {
      if (ignoreFirstClaim) {
        ignoreFirstClaim = false
        return
      }
      if (reloading) return
      reloading = true
      window.location.reload()
    })

    navigator.serviceWorker
      .register('/sw.js', { scope: '/', updateViaCache: 'none' })
      .then((registration) => {
        document.addEventListener('visibilitychange', () => {
          if (document.visibilityState !== 'visible') return
          void registration.update().catch(() => {})
        })
      })
      .catch((error) => {
        // The site still works without the worker; say why in the console for
        // a browser that refused the registration.
        console.warn('Service worker registration failed:', error)
      })
  })
})
