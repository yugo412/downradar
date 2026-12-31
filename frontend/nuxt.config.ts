import tailwindcss from '@tailwindcss/vite'

// Writes the list of hashed client assets that the service worker precaches on
// install, so even a lazy route chunk and the Inter fonts work offline on the
// first visit without waiting for every page to be opened online first.
function pwaAssetList() {
  let serverBuild = false
  return {
    name: 'downradar-pwa-assets',
    apply: 'build' as const,
    configResolved(config: { build?: { ssr?: boolean } }) {
      serverBuild = Boolean(config.build?.ssr)
    },
    generateBundle(_options: unknown, bundle: Record<string, unknown>) {
      if (serverBuild) return
      const assets = Object.keys(bundle)
        .filter((file) => /^_nuxt\/.*\.(?:js|css|woff2?|ttf|otf)$/.test(file))
        .sort()
        .map((file) => `/${file}`)
      this.emitFile({
        type: 'asset',
        fileName: '_nuxt/pwa-assets.json',
        source: JSON.stringify(assets),
      })
    },
  }
}

export default defineNuxtConfig({
  compatibilityDate: '2025-07-15',
  devtools: { enabled: false },

  modules: ['nuxt-og-image'],

  css: ['~/assets/css/main.css'],
  vite: {
    plugins: [tailwindcss(), pwaAssetList()],
  },

  ogImage: {
    defaults: {
      width: 1200,
      height: 630,
      cacheMaxAgeSeconds: 60 * 60 * 24 * 365,
    },
    // These cards are public by design and their props are only text, so there
    // is nothing to sign and no extra secret for an install to carry.
    security: {
      secret: false,
    },
  },

  // The live feed at /live is a WebSocket handed down from the API. Nitro only
  // listens for upgrades when this is on; without it the page falls back to its
  // refresh control, which is what a deployment without the setting would do.
  nitro: {
    experimental: {
      websocket: true,
    },
  },

  // Pages are rendered per request. The data under them is polled every few
  // minutes, and with the site still small it is not worth handing anyone a
  // render from up to a minute ago, which is what the old page cache did.
  // Everything the bundle needs is supplied at runtime by environment variables,
  // using Nuxt's naming convention: runtimeConfig.apiBase comes from
  // NUXT_API_BASE, runtimeConfig.internalToken from NUXT_INTERNAL_TOKEN, and
  // runtimeConfig.public.x from NUXT_PUBLIC_X.
  //
  // Never read a secret from process.env in this file. Nuxt inlines those values
  // into the bundle at build time, so a build done on a laptop would ship the
  // local secret to production and every internal check would then fail.
  routeRules: {
    // A vendor page is opened from an alert link, where the reader wants the
    // status at that moment, so the browser keeps none of it. `cache: false` is
    // what turns the cache off; `swr: false` alone is not enough in this
    // version of Nitro.
    '/:vendor': {
      swr: false,
      cache: false,
      headers: { 'cache-control': 'no-store' },
    },
    // The management and account screens are per visitor, so a shared cache
    // must never hold them. They also render on the client only, which keeps
    // any session out of the HTML.
    '/ping': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/up': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/manage/services': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/manage/services/**': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/monitors': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/monitors/**': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/account': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/account/**': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/users': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/login': { swr: false, headers: { 'cache-control': 'no-store' } },
  },

  runtimeConfig: {
    apiBase: 'http://127.0.0.1:8080',
    internalToken: '',
    public: {
      siteName: 'DownRadar',
      siteUrl: 'http://localhost:3000',
      githubRepo: '',
      // Public half of the site's Web Push VAPID keypair. The private half is
      // only ever read by the API process; an empty value keeps the button off.
      vapidPublicKey: '',
      // Umami is self-hosted and cookieless. An empty id keeps the script out of
      // local development; production supplies the live id as an env variable.
      umamiWebsiteId: '',
      // Self-hosted Umami host without scheme. The domain comes from
      // NUXT_PUBLIC_UMAMI_DOMAIN in production; when unset it points at the
      // dedicated metrics host.
      umamiDomain: 'metrics.downradar.info',
    },
  },

  app: {
    head: {
      htmlAttrs: { lang: 'en' },
      script: [
        {
          // Runs in the head, before the first paint, so there is no flash. It
          // reads the cookie itself instead of relying on the rendered head,
          // which is cached and has to stay the same for every visitor.
          //
          // A visitor with no cookie has not chosen a theme, so the light
          // theme is the default. The cookie still wins when one was picked on
          // purpose; `cmyk` is the old light theme name and now maps to light.
          innerHTML: `(function(){try{var m=document.cookie.match(/(?:^|;\\s*)theme=(dark|light|cmyk)/);var t=m?(m[1]==='dark'?'dark':'light'):'light';document.documentElement.dataset.theme=t;var c=document.querySelector('meta[name="theme-color"]');if(c)c.setAttribute('content',t==='dark'?'#12151d':'#ffffff')}catch(e){document.documentElement.dataset.theme='light'}})()`,
          tagPosition: 'head',
        },
      ],
      titleTemplate: '%s - DownRadar',
      meta: [
        { charset: 'utf-8' },
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
        { name: 'theme-color', content: '#ffffff' },
        { name: 'mobile-web-app-capable', content: 'yes' },
        { name: 'apple-mobile-web-app-capable', content: 'yes' },
        { name: 'apple-mobile-web-app-status-bar-style', content: 'default' },
        { name: 'apple-mobile-web-app-title', content: 'DownRadar' },
      ],
      link: [
        { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' },
        { rel: 'icon', type: 'image/png', sizes: '32x32', href: '/favicon-32x32.png' },
        { rel: 'icon', type: 'image/png', sizes: '16x16', href: '/favicon-16x16.png' },
        { rel: 'apple-touch-icon', sizes: '180x180', href: '/apple-touch-icon.png' },
        { rel: 'manifest', href: '/manifest.webmanifest' },
      ],
    },
  },
})
