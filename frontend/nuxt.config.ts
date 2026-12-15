import tailwindcss from '@tailwindcss/vite'

export default defineNuxtConfig({
  compatibilityDate: '2025-07-15',
  devtools: { enabled: false },

  modules: ['nuxt-og-image'],

  css: ['~/assets/css/main.css'],
  vite: {
    plugins: [tailwindcss()],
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
    '/services': { swr: false, headers: { 'cache-control': 'no-store' } },
    '/services/**': { swr: false, headers: { 'cache-control': 'no-store' } },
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
          // A visitor with no cookie has not chosen a theme, so the system
          // gets to: the dark one when the system asks for it, the light one
          // otherwise. The cookie still wins, so a theme that was picked on
          // purpose is kept.
          innerHTML: `(function(){try{var m=document.cookie.match(/(?:^|;\\s*)theme=(dark|cmyk)/);var t=m?m[1]:(window.matchMedia&&window.matchMedia('(prefers-color-scheme: dark)').matches?'dark':'cmyk');document.documentElement.dataset.theme=t}catch(e){document.documentElement.dataset.theme='cmyk'}})()`,
          tagPosition: 'head',
        },
        {
          // Self-hosted and cookieless: this counts page views at micin.web.id
          // and sets no cookie of its own. The id names the site in Umami and
          // is public, so it is kept here rather than in a runtime variable.
          src: 'https://micin.web.id/script.js',
          defer: true,
          'data-website-id': 'aa1e5cb6-88df-4100-a395-7ab322d98fac',
        },
      ],
      titleTemplate: '%s - DownRadar',
      meta: [
        { charset: 'utf-8' },
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
        { name: 'theme-color', content: '#1d232a' },
      ],
      link: [{ rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    },
  },
})
