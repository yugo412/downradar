// Load FlyonUI's browser bundle once on the client so its collapse, overlay,
// dropdown and tab components initialise for pages that use the data-* API.
// The shared navbar, menus and dialogs in the app are driven by Vue state, so
// this only adds the progressive interactions FlyonUI expects.
export default defineNuxtPlugin(async () => {
  const { HSStaticMethods } = await import('flyonui/dist/index.mjs')
  HSStaticMethods.autoInit()
})
