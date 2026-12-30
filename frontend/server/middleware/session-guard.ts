// Guards the pages that need a session, on the server, before anything renders.
//
// The client route middleware cannot do this job: it runs before the browser has
// asked the API who the visitor is, and useRequestHeaders does not carry the
// session cookie there. Reading the h3 event directly does work, and failing
// closed is the right behaviour when the API cannot be reached.
const SESSION_PREFIXES = ['/account', '/alerts', '/notifications', '/manage/services']
const ADMIN_PREFIXES = ['/users', '/tools']
const STAFF_PREFIXES = ['/alerts/all', '/manage/services/profiles', '/tools/healthcheck']
// The add form is staff's. The group list and each group's own page are public,
// because service pages link to them.
const STAFF_PATHS = ['/groups/new']
// The link in an alert email has to work without a session, even though it sits
// under a prefix that otherwise needs one.
const PUBLIC_PATHS = ['/alerts/unsubscribe']
// The per-service alerts page is open to guests too, since email alerts and
// feeds need no account. The alert list and the staff view stay behind sign-in.
function isServiceAlertPage(path: string) {
  if (!path.startsWith('/alerts/')) return false
  const rest = path.slice('/alerts/'.length)
  return rest !== '' && !rest.includes('/') && rest !== 'all' && rest !== 'unsubscribe'
}

function under(path: string, prefix: string) {
  return path === prefix || path.startsWith(`${prefix}/`)
}

export default defineEventHandler(async (event) => {
  const path = event.path.split('?')[0].replace(/\/+$/, '') || '/'
  const needsSession =
    !PUBLIC_PATHS.some((prefix) => under(path, prefix)) &&
    !isServiceAlertPage(path) &&
    SESSION_PREFIXES.some((prefix) => under(path, prefix))
  // Staff wins over the admin prefix it sits under: the tools menu now holds
  // the healthcheck, which a moderator may run, beside the broadcast only an
  // admin may send.
  const needsStaff =
    STAFF_PREFIXES.some((prefix) => under(path, prefix)) || STAFF_PATHS.includes(path)
  const needsAdmin = !needsStaff && ADMIN_PREFIXES.some((prefix) => under(path, prefix))
  if (!needsSession && !needsAdmin && !needsStaff) return

  const config = useRuntimeConfig()

  let role = ''
  try {
    const res = await $fetch<{ user: { role: string } | null }>(
      `${config.apiBase}/api/v1/auth/me`,
      {
        headers: {
          cookie: getRequestHeader(event, 'cookie') ?? '',
          'x-internal-token': config.internalToken,
        },
      },
    )
    role = res?.user?.role ?? ''
  } catch {
    role = ''
  }

  if (role === '') {
    return sendRedirect(event, `/login?next=${encodeURIComponent(path)}`, 302)
  }
  if (needsAdmin && role !== 'admin') {
    return sendRedirect(event, '/', 302)
  }
  if (needsStaff && role !== 'admin' && role !== 'moderator') {
    return sendRedirect(event, '/', 302)
  }
})
