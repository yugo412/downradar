import { renderServiceWorker } from '../utils/service-worker'

// The worker must not be cached by the browser: a new deploy changes the build
// id inside it, and the browser has to see that change to install the update.
export default defineEventHandler((event) => {
  const config = useRuntimeConfig(event)
  setHeader(event, 'Content-Type', 'text/javascript; charset=utf-8')
  setHeader(event, 'Cache-Control', 'no-cache, no-store, must-revalidate')
  setHeader(event, 'Service-Worker-Allowed', '/')
  return renderServiceWorker(config.app.buildId)
})
