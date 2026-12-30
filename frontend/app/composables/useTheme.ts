// The light theme is called `light`; both themes are set up in
// app/assets/css/main.css and the controller stores the chosen name in the
// `theme` cookie. Light is the default when a visitor has not chosen one.
export type Theme = 'light' | 'dark'

// Optional in the DOM typings, so this cast keeps the file compiling.
type ViewTransitionDocument = Document & {
  startViewTransition?: (
    update: () => void | Promise<void>,
  ) => { finished: Promise<void> }
}

// The theme is a cookie, and it is applied by the inline script in
// nuxt.config.ts before the first paint.
//
// It is deliberately NOT rendered into the head. Pages are cached for a minute,
// so a server rendered data-theme would be handed to the wrong visitor, and the
// Set-Cookie that came with it would overwrite their choice: that is why dark
// mode kept reverting to light.
//
// The cookie has no default for the same reason. A default makes Nuxt write the
// cookie on every response that did not carry one, and those responses are
// cached too.
export function useTheme() {
  const cookie = useCookie<Theme | 'cmyk'>('theme', {
    maxAge: 60 * 60 * 24 * 365,
    sameSite: 'lax',
    path: '/',
  })

  // The theme in force is the one the visitor chose, or light. `cmyk` is the
  // name the old daisyUI light theme used in the cookie, so returning visitors
  // keep their choice after the switch to FlyonUI.
  const theme = computed<Theme>(() => {
    return cookie.value === 'dark' ? 'dark' : 'light'
  })

  function apply(next: Theme) {
    if (import.meta.client) {
      document.documentElement.dataset.theme = next
      const meta = document.querySelector('meta[name="theme-color"]')
      meta?.setAttribute('content', next === 'dark' ? '#12151d' : '#ffffff')
    }
  }

  // The inline script in nuxt.config.ts applies the saved theme before first
  // paint. Re-apply it after hydration too, so a client-side remount keeps the
  // document attribute in sync with the cookie.
  if (import.meta.client) {
    onMounted(() => apply(theme.value))
  }

  // Both halves of a switch happen together, so the toggle's icon lands in the
  // same view transition snapshot.
  function commit(next: Theme) {
    cookie.value = next
    apply(next)
  }

  // One view transition instead of each widget's own colour transition.
  // FlyonUI times those separately and surfaces without a transition property
  // snapped outright; a snapshot of the page before and after blends them on
  // one clock. A switch already running, or a browser without the API, sets the
  // theme immediately.
  let transitioning = false

  function setTheme(next: Theme) {
    if (!import.meta.client) {
      commit(next)
      return
    }

    const root = document.documentElement
    const startViewTransition = (document as ViewTransitionDocument)
      .startViewTransition
    if (!startViewTransition || transitioning) {
      commit(next)
      return
    }

    transitioning = true

    // Zero the per-widget transitions while the snapshots are blended, so
    // nothing is still moving when the fade ends.
    root.classList.add('theme-switching')

    const transition = startViewTransition.call(document, async () => {
      commit(next)
      // Vue patches the toggle's icon in a microtask; waiting for it keeps the
      // new snapshot from showing the icon of the old theme.
      await nextTick()
    })

    transition.finished.finally(() => {
      root.classList.remove('theme-switching')
      transitioning = false
    })
  }

  function toggleTheme() {
    setTheme(theme.value === 'dark' ? 'light' : 'dark')
  }

  return { theme, setTheme, toggleTheme }
}
