// Client state shared by the PWA plugin, the offline banner and the pages that
// can be served from the service worker's saved copy.
export function usePwa() {
  const online = useState<boolean>('pwa:online', () => true)
  const stale = useState<boolean>('pwa:stale', () => false)
  const cachedAt = useState<string>('pwa:cachedAt', () => '')

  return { online, stale, cachedAt }
}
