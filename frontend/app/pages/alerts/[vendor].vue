<script setup lang="ts">
import type { AlertState, AlertWebhook, GroupDetail, Vendor, VendorDetail } from '~/types/api'

definePageMeta({ ssr: false })

useSeoMeta({ title: 'Alert', robots: 'noindex, nofollow' })

const { user } = useAuth()
const { vapidPublicKey } = useRuntimeConfig().public

// A visitor without an account can still ask for an email alert on the whole
// service, or read the feed source; the backend already accepts that shape.
// Components, saved alert state and the other channels stay with an account.
const isGuest = computed(() => !user.value)

const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.vendor ?? ''))
const signInLink = computed(
  () => `/login?next=${encodeURIComponent(`/alerts/${slug.value}`)}`,
)
const origin = useRequestURL().origin

// A signed-in visitor keeps the account route, which can see their own private
// monitors; a guest reads the public vendor shape.
const vendorURL = computed(() =>
  user.value
    ? `/api/v1/services/${slug.value}/status`
    : `/api/v1/vendors/${slug.value}`,
)

const {
  data: vendor,
  error: vendorError,
  refresh: refreshVendor,
} = await useFetch<VendorDetail>(vendorURL)

// The alert context shows the current incident beside the service. A poll that
// changes an incident reaches this page on the same live feed as the detail
// page, so read the vendor again instead of leaving the old incident up.
const vendorLiveRefresh = ref<ReturnType<typeof setTimeout> | undefined>(undefined)
const vendorRefreshing = ref(false)
const vendorRefreshAgain = ref(false)

async function refreshVendorFromLive() {
  if (vendorRefreshing.value) {
    vendorRefreshAgain.value = true
    return
  }
  vendorRefreshing.value = true
  try {
    await refreshVendor()
  } finally {
    vendorRefreshing.value = false
    if (vendorRefreshAgain.value) {
      vendorRefreshAgain.value = false
      void refreshVendorFromLive()
    }
  }
}

useLiveFeed((event) => {
  if (
    (event.type === 'vendor' && event.slug === slug.value) ||
    event.type === 'resync'
  ) {
    clearTimeout(vendorLiveRefresh.value)
    vendorLiveRefresh.value = setTimeout(() => {
      vendorLiveRefresh.value = undefined
      void refreshVendorFromLive()
    }, 700)
  }
})

onBeforeUnmount(() => clearTimeout(vendorLiveRefresh.value))

// The header says the name and region the way the detail page does, so a service
// with a region in its name does not repeat it in the title.
const displayName = computed(() =>
  vendor.value ? serviceDisplayName(vendor.value) : '',
)
const region = computed(() => (vendor.value ? serviceRegionCode(vendor.value) : ''))
const isMonitor = computed(() => vendor.value?.kind === 'monitor')

const componentList = computed(() => vendor.value?.componentsList ?? [])
const componentTotal = computed(
  () => componentList.value.length || vendor.value?.components || 0,
)
const operationalCount = computed(
  () => componentList.value.filter((component) => component.status === 'ok').length,
)
const openIncidents = computed(() =>
  (vendor.value?.incidents ?? []).filter((incident) => !incident.resolvedAt),
)
const latestOpenIncident = computed(() => openIncidents.value[0] ?? null)
const pollMinutes = computed(() =>
  Math.max(1, Math.round((vendor.value?.pollIntervalSeconds ?? 900) / 60)),
)

// The source is shown the way a person says it: the protocol is what the link
// carries, not what the label has to repeat.
const sourceLabel = computed(() => {
  const raw = vendor.value?.url ?? ''
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    return parsed.host + (parsed.pathname === '/' ? '' : parsed.pathname)
  } catch {
    return raw.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
  }
})

// Other services in the same group, for the sidebar. A service without a group
// has no siblings to offer and the card is left out.
const siblings = ref<Vendor[]>([])

async function loadSiblings() {
  const group = vendor.value?.group
  if (!group) {
    siblings.value = []
    return
  }
  try {
    const res = await $fetch<{ group: GroupDetail }>(
      `/api/v1/groups/${encodeURIComponent(group.slug)}`,
    )
    siblings.value = (res.group.services ?? [])
      .filter((service) => service.slug !== slug.value)
      .slice(0, 3)
  } catch {
    siblings.value = []
  }
}

if (vendorError.value?.statusCode === 404) {
  throw createError({ statusCode: 404, statusMessage: 'Service not found', fatal: true })
}

// The ways an alert can arrive, and a blank webhook the form starts from. The
// feed is the last one: it is not an alert the site keeps, so nothing about it
// is saved, but it is offered beside the others because that is where somebody
// looking for it will look.
type Way = 'email' | 'webhook' | 'telegram' | 'slack' | 'discord' | 'teams' | 'lark' | 'ntfy' | 'push' | 'rss'

function blankWebhook(): AlertWebhook {
  return { url: '', method: 'POST', headers: [], auth: 'standard', signed: false }
}

const state = ref<AlertState | null>(null)
const loading = ref(true)
const busy = ref(false)
const saved = ref(false)
const error = ref('')

// Trying a webhook, and what came back from the one that was tried.
const testing = ref(false)
const testResult = ref<{ status: number | null; response: string; error: string } | null>(null)

// The signing secret dialog. The secret it shows is held here only until the
// dialog closes: the site hands it out once, in the answer that made it.
const secretOpen = ref(false)
const secretBusy = ref(false)
const secretError = ref('')
const secretValue = ref('')
const secretRotating = ref(false)

// The sample body is long and is meant to be pasted somewhere else, so the page
// hands it over as it is shown. The button says so for a moment, then goes back
// to being pressable.
const copied = ref(false)
let copiedTimer: ReturnType<typeof setTimeout> | undefined

// Which way is being paused while the request is in flight.
const pausing = ref<Way | ''>('')

// What the form holds. The address is what the email way goes to, so an empty one
// is the way being off; the webhook is the same, with an empty URL, and the chat
// with an empty chat id. The bot is the subscriber's own, so its token is filled
// in when it is saved and masked until the eye in the field is pressed.
const email = ref('')
const hook = ref<AlertWebhook>(blankWebhook())
const chat = ref('')
const botToken = ref('')
const way = ref<Way>('email')

// The webhook settings, the body it carries and the calls it made are three
// different questions, so the panel gives each one a tab instead of one long
// column.
type WebhookTab = 'alert' | 'sample' | 'log'
const webhookTab = ref<WebhookTab>('alert')

// The panel that is open is part of the address, so a link to one opens it. The
// hash is the way's own name: #email, #webhook, #telegram, #slack, #discord,
// #teams, #lark, #ntfy, #rss.
const ways = ['email', 'push', 'webhook', 'telegram', 'slack', 'discord', 'teams', 'lark', 'ntfy', 'rss'] as const

function isWay(value: string): value is Way {
  return (ways as readonly string[]).includes(value)
}

function hashWay(): Way | null {
  const hash = route.hash.replace(/^#/, '')
  return isWay(hash) ? hash : null
}

function selectWay(next: Way) {
  way.value = next
  if (route.hash !== '#' + next) {
    router.replace({ hash: '#' + next })
  }
}

// A hand-edited address or a back button changes the hash without going through
// selectWay, so the panel follows it.
watch(
  () => route.hash,
  (hash) => {
    const next = hash.replace(/^#/, '')
    if (isWay(next) && next !== way.value) way.value = next
  },
)

// The Slack way is a URL rather than a chat: the incoming webhook Slack makes for
// the channel. It is a secret, so the field masks it and offers to show it.
const slackURL = ref('')

// The Discord way is the same kind of thing: the incoming webhook Discord makes
// for a channel, kept masked like the Slack one.
const discordURL = ref('')

// Teams is a Workflows webhook: the workflow decides which channel or chat the
// card lands in. It is kept masked like the other webhook URLs.
const teamsURL = ref('')

// Lark is the custom bot webhook of a group and, when the group requires it, the
// secret that signs each call.
const larkURL = ref('')
const larkSecret = ref('')

// ntfy is a topic URL and, when the topic is protected, the access token that
// publishes to it. The address starts from the public server so a subscriber
// only has to add the topic; the token stays masked.
const NTFY_DEFAULT_URL = 'https://ntfy.sh/'
const ntfyURL = ref(NTFY_DEFAULT_URL)
const ntfyToken = ref('')

// Web Push is a switch on this alert. The devices themselves belong to the
// account and are managed by PushDevices in the panel.
const pushAlertOn = ref(false)
const guestPushToken = ref('')
import type { BrowserPushSubscription } from '~/utils/push'
const guestSubscription = ref<BrowserPushSubscription | null>(null)
const guestPushSaved = ref(false)

// Trying the chat, and what the chat service answered. It is a message like a
// delivery, so what comes back is whether it arrived rather than a body.
const trying = ref(false)
const testAnswer = ref<{ ok: boolean; error: string } | null>(null)

// Trying the Slack channel, which answers whether the message arrived.
const slackTrying = ref(false)
const slackAnswer = ref<{ ok: boolean; error: string } | null>(null)

// Trying the Discord channel, which answers the same way.
const discordTrying = ref(false)
const discordAnswer = ref<{ ok: boolean; error: string } | null>(null)

// Trying the Teams workflow, which answers whether the card arrived.
const teamsTrying = ref(false)
const teamsAnswer = ref<{ ok: boolean; error: string } | null>(null)

// Trying the Lark group, whose answer includes its own code when it refuses.
const larkTrying = ref(false)
const larkAnswer = ref<{ ok: boolean; code: number; error: string } | null>(null)

// Trying the ntfy topic, which answers whether the notification was published.
const ntfyTrying = ref(false)
const ntfyAnswer = ref<{ ok: boolean; error: string } | null>(null)

// Disconnecting is a save of its own: it stops one way and leaves the other
// ways and what the alert watches exactly as they were.
const disconnecting = ref(false)
const discordDisconnecting = ref(false)

// What an install answered, in the address the callback sent the browser back
// with. It is read once and taken out of the address, so a reload does not say
// it again. The channel itself arrives with the alert, not here.
const slackNotice = ref<{ ok: boolean; text: string } | null>(null)
const discordNotice = ref<{ ok: boolean; text: string } | null>(null)

// What the email reports on. A call reports on the whole service, whatever is
// picked here, because its body says what the service looks like now.
const whole = ref(true)
const picked = ref<string[]>([])

// What the alert covers. New alerts default to status changes plus incidents
// opened and resolved; existing alerts keep what the API says, which after the
// migration is status only until their owner turns incidents on. Incident
// updates are opt-in beta and off by default.
const DEFAULT_NEW_EVENTS = ['status', 'incident_opened', 'incident_resolved']
const events = ref<string[]>([...DEFAULT_NEW_EVENTS])
const supportsIncidents = computed(
  () => vendor.value?.supportsIncidents === true && !isMonitor.value,
)
const componentOnly = computed(() => !whole.value && picked.value.length > 0)

function defaultEventsFor(supported: boolean) {
  return supported ? [...DEFAULT_NEW_EVENTS] : ['status']
}

function applyEventKinds(kinds: string[] | undefined, subscribed: boolean) {
  if (subscribed && kinds && kinds.length) {
    events.value = supportsIncidents.value
      ? [...kinds]
      : kinds.filter((kind) => kind === 'status')
    return
  }
  events.value = defaultEventsFor(supportsIncidents.value)
}

const emailsOn = computed(() => email.value.trim() !== '')
const callsOn = computed(() => hook.value.url.trim() !== '')
const chatsOn = computed(() => chat.value.trim() !== '')
const slackOn = computed(() => slackURL.value.trim() !== '')
const discordOn = computed(() => discordURL.value.trim() !== '')
const teamsOn = computed(() => teamsURL.value.trim() !== '')
const larkOn = computed(() => larkURL.value.trim() !== '')

// A topic URL with no topic after the host is just the empty starting address,
// so it does not count as a way of being told anything.
const ntfyAddress = computed(() => {
  const url = ntfyURL.value.trim()
  if (url === '') return ''
  try {
    const parsed = new URL(url)
    if (parsed.pathname.replace(/^\/+|\/+$/g, '') === '') return ''
  } catch {
    return url
  }
  return url
})
const ntfyOn = computed(() => ntfyAddress.value !== '')
const anyWay = computed(
  () =>
    emailsOn.value ||
    pushAlertOn.value ||
    callsOn.value ||
    chatsOn.value ||
    slackOn.value ||
    discordOn.value ||
    teamsOn.value ||
    larkOn.value ||
    ntfyOn.value,
)

// The rows of the channel list, with the state the preview's On/Off badge shows.
const channelRows = computed<
  { way: Way; label: string; icon: Way; on: boolean; paused: boolean; disabled: boolean }[]
>(() => {
  const rows = [
    { way: 'email', label: 'Email', icon: 'email', on: savedEmail.value !== '', paused: emailPaused.value },
    { way: 'push', label: 'Web Push', icon: 'push', on: pushConfigured.value, paused: pushPaused.value },
    { way: 'webhook', label: 'Webhook', icon: 'webhook', on: savedWebhook.value !== '', paused: webhookPaused.value },
    { way: 'telegram', label: 'Telegram', icon: 'telegram', on: savedTelegram.value !== '', paused: telegramPaused.value },
    { way: 'slack', label: 'Slack', icon: 'slack', on: savedSlack.value !== '', paused: slackPaused.value },
    { way: 'discord', label: 'Discord', icon: 'discord', on: savedDiscord.value !== '', paused: discordPaused.value },
    { way: 'teams', label: 'Microsoft Teams', icon: 'teams', on: savedTeams.value !== '', paused: teamsPaused.value },
    { way: 'lark', label: 'Lark', icon: 'lark', on: savedLark.value !== '', paused: larkPaused.value },
    { way: 'ntfy', label: 'ntfy', icon: 'ntfy', on: savedNtfy.value !== '', paused: ntfyPaused.value },
  ] as { way: Way; label: string; icon: Way; on: boolean; paused: boolean }[]
  return rows.map((row) => ({
    ...row,
    disabled: isGuest.value && row.way !== 'email' && row.way !== 'push',
  }))
})

// What is wrong with the webhook URL as it stands. An empty one is not wrong:
// that is how the calls are stopped. Anything else has to be an address the
// server could really call, and the page says so at the field rather than
// letting Save, or a test call, go out to something that is not an address.
const hookProblem = computed(() => {
  const url = hook.value.url.trim()
  if (url === '') return ''
  if (url.length > 1024) return 'that web address is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like a web address. It needs http:// or https:// and a host.'
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return 'a web address to call has to start with http:// or https://.'
  }
  return ''
})

// What is wrong with the Slack URL as it stands. An empty one is not wrong: that
// is how the messages are stopped. Anything else has to be an incoming webhook
// URL of the kind Slack itself makes for a channel.
const slackProblem = computed(() => {
  const url = slackURL.value.trim()
  if (url === '') return ''
  if (url.length > 1024) return 'that Slack webhook URL is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like a Slack webhook URL.'
  }
  const host = parsed.hostname
  if (
    parsed.protocol !== 'https:' ||
    (host !== 'hooks.slack.com' && host !== 'hooks.slack-gov.com') ||
    !parsed.pathname.startsWith('/services/')
  ) {
    return 'paste the incoming webhook URL Slack gives you, starting with https://hooks.slack.com/services/.'
  }
  return ''
})

// What is wrong with the Discord URL as it stands. Discord's own webhooks are
// the only kind that can be pasted here, so the host and path are checked too
// rather than only that the string is an address.
const discordProblem = computed(() => {
  const url = discordURL.value.trim()
  if (url === '') return ''
  if (url.length > 1024) return 'that Discord webhook URL is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like a Discord webhook URL.'
  }
  const host = parsed.hostname
  const discordHost =
    host === 'discord.com' ||
    host === 'discordapp.com' ||
    host === 'ptb.discord.com' ||
    host === 'canary.discord.com'
  if (
    parsed.protocol !== 'https:' ||
    !discordHost ||
    !parsed.pathname.startsWith('/api/webhooks/')
  ) {
    return 'paste the incoming webhook URL Discord gives you, starting with https://discord.com/api/webhooks/.'
  }
  return ''
})

// What is wrong with the Teams webhook as it stands. A Workflows URL can live
// on logic.azure.com or the newer Power Platform host, so the page only insists
// on a secure address here and leaves the rest to the workflow.
const teamsProblem = computed(() => {
  const url = teamsURL.value.trim()
  if (url === '') return ''
  if (url.length > 2048) return 'that Teams webhook URL is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like a Teams webhook URL.'
  }
  if (parsed.protocol !== 'https:' || !parsed.hostname) {
    return 'paste the Workflows webhook URL Teams gives you, starting with https://.'
  }
  return ''
})

// What is wrong with the Lark webhook as it stands. Lark and Feishu use their own
// hosts, so a URL that is only an address is not enough to look like a bot.
const larkProblem = computed(() => {
  const url = larkURL.value.trim()
  if (url === '') return ''
  if (url.length > 1024) return 'that Lark webhook URL is too long.'
  if (larkSecret.value.trim().length > 512) return 'that Lark signing secret is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like a Lark webhook URL.'
  }
  if (
    parsed.protocol !== 'https:' ||
    (parsed.hostname !== 'open.larksuite.com' && parsed.hostname !== 'open.feishu.cn') ||
    !parsed.pathname.startsWith('/open-apis/bot/v2/hook/')
  ) {
    return 'paste the custom bot webhook from Lark, starting with https://open.larksuite.com/open-apis/bot/v2/hook/.'
  }
  return ''
})

// What is wrong with the ntfy topic as it stands. A self-hosted server can use
// any host, so the page only checks for an address with a topic after it rather
// than a particular server name. The empty starting address is not an error:
// that is simply the way being off.
const ntfyProblem = computed(() => {
  const url = ntfyURL.value.trim()
  if (url === '') return ''
  if (url.length > 1024) return 'that ntfy topic URL is too long.'
  if (ntfyToken.value.trim().length > 512) return 'that ntfy access token is too long.'

  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return 'that does not look like an ntfy topic URL.'
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return 'an ntfy topic URL has to start with http:// or https://.'
  }
  return ''
})

// A subscriber only has to add the topic, so a fresh address starts with the
// cursor at its end. A bare topic typed over the whole field is put back on
// ntfy.sh when the field is left, and anything with a host but no scheme gets
// the scheme it needs.
function placeNtfyCursor(event: FocusEvent) {
  const input = event.target as HTMLInputElement
  if (input.value !== NTFY_DEFAULT_URL) return
  input.setSelectionRange(input.value.length, input.value.length)
}

function normalizeNtfyURL() {
  const url = ntfyURL.value.trim()
  if (url === '' || url.includes('://')) return
  ntfyURL.value = /^[A-Za-z0-9_-]+$/.test(url) ? NTFY_DEFAULT_URL + url : 'https://' + url
}

// An address, a chat, a Slack channel, a Discord channel, a Teams channel, a
// Lark group or an ntfy topic with nothing picked beside it would be a way of
// being told nothing, since each reports on what was picked.
const nothingToTellAbout = computed(
  () =>
    (emailsOn.value ||
      pushAlertOn.value ||
      chatsOn.value ||
      slackOn.value ||
      discordOn.value ||
      teamsOn.value ||
      larkOn.value ||
      ntfyOn.value) &&
    !whole.value &&
    picked.value.length === 0,
)

const guestPushNeedsDevice = computed(
  () => isGuest.value && pushAlertOn.value && !guestSubscription.value && !guestPushToken.value,
)

const noEvents = computed(() => events.value.length === 0)

const saveDisabled = computed(
  () =>
    busy.value ||
    nothingToTellAbout.value ||
    noEvents.value ||
    guestPushNeedsDevice.value ||
    (!anyWay.value && !state.value?.subscribed) ||
    !!hookProblem.value ||
    !!slackProblem.value ||
    !!discordProblem.value ||
    !!teamsProblem.value ||
    !!larkProblem.value ||
    !!ntfyProblem.value,
)

const saveHint = computed(() => {
  if (noEvents.value) return 'pick at least one event to be told about.'
  if (nothingToTellAbout.value) return 'pick at least one thing to be told about.'
  if (guestPushNeedsDevice.value) return 'turn on Web Push for this browser first.'
  if (!anyWay.value && !state.value?.subscribed) {
    return isGuest.value
      ? 'an alert needs an email address or browser push.'
      : 'an alert needs an address, web push, a webhook, a chat, a Slack channel, a Discord channel, a Teams channel, a Lark group or an ntfy topic to arrive on.'
  }
  return ''
})

// What the saved ways are, which is what a switch can be asked about: a way has
// to exist before it can be paused, and what the fields hold and have not been
// saved yet is not a way yet.
const savedEmail = computed(() => String(state.value?.email ?? ''))
const savedWebhook = computed(() => String(state.value?.webhook?.url ?? ''))
const savedTelegram = computed(() => String(state.value?.telegram ?? ''))
const savedSlack = computed(() => String(state.value?.slack ?? ''))
const slackChannel = computed(() => String(state.value?.slackChannel ?? ''))
const savedDiscord = computed(() => String(state.value?.discord ?? ''))
const discordChannel = computed(() => String(state.value?.discordChannel ?? ''))
const savedTeams = computed(() => String(state.value?.teams ?? ''))
const savedLark = computed(() => String(state.value?.lark ?? ''))
const savedNtfy = computed(() => String(state.value?.ntfy ?? ''))
const savedPush = computed(() => state.value?.push === true)
const pushPaused = computed(() => state.value?.pushPaused === true)
const pushPublicKeyValue = computed(() => state.value?.pushPublicKey || vapidPublicKey)
const pushEnabledValue = computed(() => state.value?.pushEnabled === true)
const emailPaused = computed(() => state.value?.emailPaused === true)
const webhookPaused = computed(() => state.value?.webhookPaused === true)
const telegramPaused = computed(() => state.value?.telegramPaused === true)
const slackPaused = computed(() => state.value?.slackPaused === true)
const discordPaused = computed(() => state.value?.discordPaused === true)
const teamsPaused = computed(() => state.value?.teamsPaused === true)
const larkPaused = computed(() => state.value?.larkPaused === true)
const ntfyPaused = computed(() => state.value?.ntfyPaused === true)
const larkDelivery = computed(() =>
  (state.value?.channelStatus ?? []).find((status) => status.kind === 'lark'),
)
const ntfyDelivery = computed(() =>
  (state.value?.channelStatus ?? []).find((status) => status.kind === 'ntfy'),
)
const pushDelivery = computed(() =>
  (state.value?.channelStatus ?? []).find((status) => status.kind === 'push'),
)

// A token belongs to the topic it was saved for, so changing the topic clears
// the one the page was holding. The first change is the page filling itself in,
// which must keep the token it just read.
watch(ntfyURL, (url, before) => {
  if (before === '' || url.trim() === savedNtfy.value) return
  ntfyToken.value = ''
})

// Whether the site has a Slack or Discord app to install in one click. Without
// one the panel keeps the manual webhook path and says why the button is not
// offered.
const slackEnabled = computed(() => state.value?.slackEnabled === true)
const discordEnabled = computed(() => state.value?.discordEnabled === true)

// A message that reports on nothing would never have anything to say.
const slackNothingToPost = computed(() => !whole.value && picked.value.length === 0)
const discordNothingToPost = computed(() => !whole.value && picked.value.length === 0)

// Whether the site has a sender loop at all, which is what decides if a chat is
// offered.
const telegramEnabled = computed(() => state.value?.telegramEnabled === true)

// Nothing arrives when every way the alert has is quiet. The account screen and
// the bell already call that paused; the banner says the same here.
const nothingArriving = computed(() => {
  const ways = [
    { set: savedEmail.value !== '', paused: emailPaused.value },
    { set: savedWebhook.value !== '', paused: webhookPaused.value },
    { set: savedTelegram.value !== '', paused: telegramPaused.value },
    { set: savedSlack.value !== '', paused: slackPaused.value },
    { set: savedDiscord.value !== '', paused: discordPaused.value },
    { set: savedTeams.value !== '', paused: teamsPaused.value },
    { set: savedLark.value !== '', paused: larkPaused.value },
    { set: savedNtfy.value !== '', paused: ntfyPaused.value },
    { set: savedPush.value, paused: pushPaused.value },
  ].filter((way) => way.set)
  return state.value?.subscribed === true && ways.length > 0 && ways.every((way) => way.paused)
})

// The address on the account, offered as a one click fill in the email panel
// while the field is empty.
const accountEmail = computed(() => String(user.value?.email ?? ''))

// The calls this alert made lately, which is what the webhook panel shows under
// the switch: what it does, rather than only what it is set to.
const calls = computed(() => state.value?.calls ?? [])

// The log keeps the last fifty calls, so it is read twenty at a time. The page
// clamps rather than letting a shorter log leave the reader on an empty page.
const CALL_PAGE_SIZE = 20
const callPage = ref(1)
const callPages = computed(() => Math.max(1, Math.ceil(calls.value.length / CALL_PAGE_SIZE)))
const currentCallPage = computed(() => Math.min(callPage.value, callPages.value))
const pagedCalls = computed(() =>
  calls.value.slice(
    (currentCallPage.value - 1) * CALL_PAGE_SIZE,
    currentCallPage.value * CALL_PAGE_SIZE,
  ),
)

watch(
  () => calls.value.length,
  () => {
    if (callPage.value > callPages.value) callPage.value = callPages.value
  },
)

function statusClass(status: number | null) {
  if (status === null) return 'badge-error'
  return status >= 200 && status < 300 ? 'badge-success' : 'badge-error'
}

const placeholderHint = [
  { token: '{{service}}', says: 'the service’s name' },
  { token: '{{slug}}', says: 'its address on this site' },
  { token: '{{component}}', says: 'the component that changed, empty for the whole service' },
  { token: '{{from}}', says: 'the state it left' },
  { token: '{{to}}', says: 'the state it is in now' },
  { token: '{{at}}', says: 'when it changed, as an RFC 3339 timestamp' },
  { token: '{{url}}', says: 'the incident link for an incident event, otherwise the service’s page here' },
  { token: '{{text}}', says: 'a sentence about the change or incident, ready to send' },
  { token: '{{event}}', says: 'status, incident_opened, incident_resolved or incident_updated' },
  { token: '{{incident}}', says: 'the incident title, empty when there is none' },
  { token: '{{incident_status}}', says: 'the incident status, empty when there is none' },
  { token: '{{incident_impact}}', says: 'the incident impact, empty when there is none' },
  { token: '{{incident_url}}', says: 'the link to the incident or the incidents tab, empty when there is none' },
]

// What a call carries, shown as the call would look for this service: its own
// name and components are real, and the part that only the call can know is an
// example. The statuses are the names this site stores them as.
const sample = computed(() => {
  const components = vendor.value?.componentsList ?? []
  return JSON.stringify(
    {
      event: 'status',
      service: {
        name: vendor.value?.name ?? '',
        slug: slug.value,
        url: `${origin}/${slug.value}`,
        status: vendor.value?.status ?? 'unknown',
      },
      changed: {
        component: components[0]?.name ?? '',
        from: 'ok',
        to: 'major',
        at: '2026-01-31T09:30:00Z',
        text: `${vendor.value?.name ?? 'The service'} is now Major outage`,
      },
      components: components.map((component) => ({
        name: component.name,
        group: component.group ?? '',
        status: component.status,
      })),
    },
    null,
    2,
  )
})

const pushDevicesRef = ref<InstanceType<typeof PushDevices> | null>(null)
// One source of truth for the Web Push channel state: the signed-in state comes
// from the saved alert, while a guest's pending alert uses pushAlertOn until it
// is saved. Both the sidebar switch and the panel toggle read and write this.
const pushPanelOn = computed(() => pushAlertOn.value)
const pushPanelPaused = computed(() => (isGuest.value ? false : pushPaused.value))
// Configured means the channel exists for this alert (saved or held for a
// pending guest save); only then is the sidebar switch interactive, like Email.
const pushConfigured = computed(() =>
  isGuest.value
    ? Boolean(guestPushToken.value || state.value?.push === true || pushAlertOn.value)
    : savedPush.value,
)
const pushBusy = ref(false)

function setPushLocal(on: boolean) {
  pushAlertOn.value = on
  const current = state.value
  if (current && current.push === true) {
    current.pushPaused = !on
  }
}

async function savePushState(on: boolean) {
  if (!state.value) return
  if (isGuest.value) {
    if (!guestPushToken.value) {
      pushAlertOn.value = on
      return
    }
    await $fetch(`/api/v1/alerts/${encodeURIComponent(guestPushToken.value)}`, {
      method: 'PATCH',
      body: { paused: !on },
    })
    pushAlertOn.value = on
    state.value.push = true
    state.value.pushPaused = !on
    return
  }
  if (state.value.push === true) {
    await $fetch(`/api/v1/vendors/${slug.value}/alerts/pause`, {
      method: 'POST',
      body: { kind: 'push', paused: !on },
    })
    state.value.pushPaused = !on
    return
  }
  if (on && state.value.subscribed) {
    // The alert exists with other channels; saving writes the new push channel.
    await save()
  }
}

// One handler for the sidebar switch and the panel switch. Turning push on asks
// for notification permission and subscribes this browser in the same click;
// turning it off pauses the channel and leaves the browser device registered so
// the switch can be turned back on without another permission prompt.
async function togglePush(on: boolean) {
  if (pushBusy.value || pausing.value) return
  const effective = pushConfigured.value && !pushPaused.value
  if (effective === on) return
  error.value = ''

  if (on) {
    pushBusy.value = true
    pausing.value = 'push'
    try {
      if (pushDevicesRef.value) {
        const ok = await pushDevicesRef.value.requestEnable()
        if (!ok) return
      }
      setPushLocal(true)
      await savePushState(true)
    } catch (err) {
      error.value = apiError(err)
    } finally {
      pausing.value = ''
      pushBusy.value = false
    }
    return
  }

  pausing.value = 'push'
  pushBusy.value = true
  try {
    if (isGuest.value && !guestPushToken.value && pushDevicesRef.value) {
      await pushDevicesRef.value.turnOff()
    }
    setPushLocal(false)
    await savePushState(false)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    pausing.value = ''
    pushBusy.value = false
  }
}

function clearGuestPush() {
  guestPushToken.value = ''
  guestSubscription.value = null
  pushAlertOn.value = false
  if (state.value) {
    state.value.push = false
    state.value.pushPaused = false
  }
  try {
    window.localStorage.removeItem(`dr_push_token_${slug.value}`)
  } catch {
    // Storage may be unavailable in a private window.
  }
}

function onPushSubscription(payload: BrowserPushSubscription | null) {
  guestSubscription.value = payload
  if (isGuest.value && payload && !guestPushToken.value) pushAlertOn.value = true
}

onMounted(async () => {
  await load()
  void loadSiblings()

  const slackResult = String(route.query.slack ?? '')
  if (slackResult) {
    showSlackResult()
    return
  }

  const discordResult = String(route.query.discord ?? '')
  if (discordResult) {
    showDiscordResult()
    return
  }

  const next = hashWay()
  if (next) way.value = next

  // Keep the address naming the panel that is open, even when the panel was
  // picked by what the alert already has.
  if (route.hash !== '#' + way.value) {
    router.replace({ hash: '#' + way.value })
  }
})

async function load() {
  // A guest has no account; the address and an optional push token identify the
  // alert. The public read still says whether Web Push is available.
  if (isGuest.value) {
    try {
      const stored = window.localStorage.getItem(`dr_push_token_${slug.value}`) || ''
      if (stored) guestPushToken.value = stored
      const query = guestPushToken.value ? `?token=${encodeURIComponent(guestPushToken.value)}` : ''
      const res = await $fetch<AlertState>(`/api/v1/vendors/${slug.value}/alert${query}`)
      state.value = res
      email.value = res.subscribed ? res.email ?? '' : ''
      pushAlertOn.value = res.subscribed ? res.push === true && res.pushPaused !== true : false
      guestPushSaved.value = res.push === true
      applyEventKinds(res.eventKinds, res.subscribed === true)
    } catch {
      state.value = null
    } finally {
      loading.value = false
    }
    return
  }

  try {
    const res = await $fetch<AlertState>(`/api/v1/vendors/${slug.value}/alerts`)
    state.value = res
    testResult.value = null

    // A way that is off shows as empty, which is also how it is turned off again.
    // The address on the account is offered as a one click fill instead of being
    // put in the field, since anything in the field is saved with the alert: a
    // webhook alone used to bring the address along with it.
    email.value = res.subscribed ? res.email ?? '' : ''
    hook.value = res.webhook
      ? { ...blankWebhook(), ...res.webhook }
      : blankWebhook()
    chat.value = res.subscribed ? res.telegram ?? '' : ''
    botToken.value = res.subscribed ? res.telegramBot ?? '' : ''
    slackURL.value = res.subscribed ? res.slack ?? '' : ''
    discordURL.value = res.subscribed ? res.discord ?? '' : ''
    teamsURL.value = res.subscribed ? res.teams ?? '' : ''
    larkURL.value = res.subscribed ? res.lark ?? '' : ''
    larkSecret.value = res.subscribed ? res.larkSecret ?? '' : ''
    ntfyURL.value = res.subscribed ? res.ntfy || NTFY_DEFAULT_URL : NTFY_DEFAULT_URL
    ntfyToken.value = res.subscribed ? res.ntfyToken ?? '' : ''
    pushAlertOn.value = res.subscribed ? res.push === true && res.pushPaused !== true : false
    testAnswer.value = null
    slackAnswer.value = null
    discordAnswer.value = null
    teamsAnswer.value = null
    larkAnswer.value = null
    ntfyAnswer.value = null

    whole.value = res.subscribed ? res.wholeService ?? true : true
    picked.value = res.subscribed ? res.components ?? [] : []
    applyEventKinds(res.eventKinds, res.subscribed === true)

    // The way that is already set up decides which panel opens. With more than
    // one there is no single answer, so the page keeps the panel it opened with.
    const setWays: Way[] = []
    if (res.email) setWays.push('email')
    if (res.webhook?.url) setWays.push('webhook')
    if (res.telegram) setWays.push('telegram')
    if (res.slack) setWays.push('slack')
    if (res.discord) setWays.push('discord')
    if (res.teams) setWays.push('teams')
    if (res.lark) setWays.push('lark')
    if (res.ntfy) setWays.push('ntfy')
    if (res.push) setWays.push('push')
    if (res.subscribed && setWays.length === 1) {
      const only = setWays[0]
      if (only) way.value = only
    }
  } catch (err) {
    error.value = apiError(err, 'Could not load this alert.')
  } finally {
    loading.value = false
  }
}

// What the callback said when Slack sent the browser back. The reason is in the
// address rather than in the answer, because the install is a navigation. It is
// read once and taken out of the address so a reload does not say it again.
function showSlackResult() {
  const result = String(route.query.slack ?? '')
  if (!result) return

  const messages: Record<string, { ok: boolean; text: string }> = {
    connected: {
      ok: true,
      text: 'Slack is connected. The channel is saved with this alert.',
    },
    refused: {
      ok: false,
      text: 'Slack was not connected. Nothing changed.',
    },
    limit: {
      ok: false,
      text: 'Your account has reached its limit of services. Remove one from your alerts page first.',
    },
    pick: {
      ok: false,
      text: 'Pick the whole service or at least one component before connecting Slack.',
    },
    'too-many': {
      ok: false,
      text: 'This alert picks too many things to connect in one click. Pick the whole service instead.',
    },
    unavailable: {
      ok: false,
      text: 'Adding to Slack is not set up on this site. Paste a webhook URL below instead.',
    },
    failed: {
      ok: false,
      text: 'Slack could not be connected. Try again.',
    },
  }
  slackNotice.value = messages[result] ?? messages.failed
  way.value = 'slack'

  const query = { ...route.query }
  delete query.slack
  router.replace({ query, hash: '#slack' })
}

// What the callback said when Discord sent the browser back. The reason is in
// the address rather than in the answer, because the install is a navigation.
function showDiscordResult() {
  const result = String(route.query.discord ?? '')
  if (!result) return

  const messages: Record<string, { ok: boolean; text: string }> = {
    connected: {
      ok: true,
      text: 'Discord is connected. The channel is saved with this alert.',
    },
    refused: {
      ok: false,
      text: 'Discord was not connected. Nothing changed.',
    },
    limit: {
      ok: false,
      text: 'Your account has reached its limit of services. Remove one from your alerts page first.',
    },
    pick: {
      ok: false,
      text: 'Pick the whole service or at least one component before connecting Discord.',
    },
    'too-many': {
      ok: false,
      text: 'This alert picks too many things to connect in one click. Pick the whole service instead.',
    },
    unavailable: {
      ok: false,
      text: 'Adding to Discord is not set up on this site. Paste a webhook URL below instead.',
    },
    failed: {
      ok: false,
      text: 'Discord could not be connected. Try again.',
    },
  }
  discordNotice.value = messages[result] ?? messages.failed
  way.value = 'discord'

  const query = { ...route.query }
  delete query.discord
  router.replace({ query, hash: '#discord' })
}

// One click installs the site's Slack app. What the page holds is saved first,
// so an address or a chat typed but not saved yet is not left behind by the trip
// to Slack. A page with no other way has nothing to save before the callback
// writes the channel with the picks below.
async function connectSlack() {
  if (!slackEnabled.value || slackNothingToPost.value || busy.value) return
  if (
    hookProblem.value ||
    slackProblem.value ||
    discordProblem.value ||
    teamsProblem.value ||
    larkProblem.value ||
    ntfyProblem.value
  )
    return

  if (anyWay.value) {
    await save()
    if (busy.value || error.value || secretOpen.value) return
  }

  const query = new URLSearchParams({ wholeService: String(whole.value) })
  for (const id of picked.value) query.append('components', id)
  window.location.href =
    `/api/v1/vendors/${encodeURIComponent(slug.value)}/alerts/slack/connect?` +
    query.toString()
}

// Stopping the channel is the same save the page already makes, with an empty
// URL and the targets the alert already has. Naming only Slack leaves the other
// ways alone, so nothing else about the alert changes.
async function disconnectSlack() {
  if (!savedSlack.value || disconnecting.value) return

  disconnecting.value = true
  slackNotice.value = null

  try {
    await $fetch(`/api/v1/vendors/${slug.value}/alerts`, {
      method: 'POST',
      body: {
        slack: { url: '' },
        wholeService: state.value?.wholeService ?? true,
        components: state.value?.components ?? [],
      },
    })
    await load()
    slackNotice.value = {
      ok: true,
      text: 'Slack is disconnected. Nothing else about this alert changed.',
    }
  } catch (err) {
    slackNotice.value = {
      ok: false,
      text: apiError(err, 'Could not disconnect Slack.'),
    }
  } finally {
    disconnecting.value = false
  }
}

// One click installs the site's Discord app. What the page holds is saved first,
// so an address or a chat typed but not saved yet is not left behind by the trip
// to Discord.
async function connectDiscord() {
  if (!discordEnabled.value || discordNothingToPost.value || busy.value) return
  if (
    hookProblem.value ||
    slackProblem.value ||
    discordProblem.value ||
    teamsProblem.value ||
    larkProblem.value ||
    ntfyProblem.value
  )
    return

  if (anyWay.value) {
    await save()
    if (busy.value || error.value || secretOpen.value) return
  }

  const query = new URLSearchParams({ wholeService: String(whole.value) })
  for (const id of picked.value) query.append('components', id)
  window.location.href =
    `/api/v1/vendors/${encodeURIComponent(slug.value)}/alerts/discord/connect?` +
    query.toString()
}

// Stopping the channel is the same save the page already makes, with an empty
// URL and the targets the alert already has. Naming only Discord leaves the
// other ways alone.
async function disconnectDiscord() {
  if (!savedDiscord.value || discordDisconnecting.value) return

  discordDisconnecting.value = true
  discordNotice.value = null

  try {
    await $fetch(`/api/v1/vendors/${slug.value}/alerts`, {
      method: 'POST',
      body: {
        discord: { url: '' },
        wholeService: state.value?.wholeService ?? true,
        components: state.value?.components ?? [],
      },
    })
    await load()
    discordNotice.value = {
      ok: true,
      text: 'Discord is disconnected. Nothing else about this alert changed.',
    }
  } catch (err) {
    discordNotice.value = {
      ok: false,
      text: apiError(err, 'Could not disconnect Discord.'),
    }
  } finally {
    discordDisconnecting.value = false
  }
}

// What a save sends: the whole alert every time, so what is off stays off. An
// empty URL is a webhook, a Slack channel, a Discord channel, a Teams channel, a
// Lark group or an ntfy topic being stopped rather than one being left as it was,
// and the same goes for the chat.
// generateSecret asks for a fresh signing secret in the same save, which is the
// only way one is made.
function alertBody(generateSecret = false) {
  // A guest subscription is the email address and/or browser push on the whole
  // service; sending empty channel objects would read as naming those channels
  // and be refused. Components are never sent by a guest.
  if (isGuest.value) {
    const body: Record<string, unknown> = {
      email: email.value.trim(),
      push: pushAlertOn.value,
      wholeService: true,
      eventKinds: events.value,
    }
    if (guestPushToken.value) body.pushToken = guestPushToken.value
    if (pushAlertOn.value && guestSubscription.value) body.pushSubscription = guestSubscription.value
    return body
  }

  return {
    email: email.value.trim(),
    webhook: callsOn.value
      ? {
          url: hook.value.url.trim(),
          method: hook.value.method,
          headers: hook.value.headers,
          auth: hook.value.auth,
          generateSecret,
        }
      : { url: '' },
    telegram: { chatId: chat.value.trim(), botToken: botToken.value.trim() },
    slack: { url: slackURL.value.trim() },
    discord: { url: discordURL.value.trim() },
    teams: { url: teamsURL.value.trim() },
    lark: { url: larkURL.value.trim(), secret: larkSecret.value.trim() },
    ntfy: { url: ntfyAddress.value, accessToken: ntfyToken.value.trim() },
    push: pushAlertOn.value,
    wholeService: whole.value,
    components: picked.value,
    eventKinds: events.value,
  }
}

type SaveAnswer = { status: string; webhookSecret?: string; pushToken?: string }

async function save() {
  if (
    hookProblem.value ||
    slackProblem.value ||
    discordProblem.value ||
    teamsProblem.value ||
    larkProblem.value ||
    ntfyProblem.value
  )
    return

  // A signed webhook needs a secret before it can be saved. The dialog is opened
  // instead of refusing at the banner: making the secret is the same save, and
  // the page says so there.
  if (callsOn.value && hook.value.auth === 'standard' && !hook.value.signed) {
    openSecret()
    return
  }

  busy.value = true
  error.value = ''
  saved.value = false

  try {
    const res = await $fetch<SaveAnswer>(`/api/v1/vendors/${slug.value}/alerts`, {
      method: 'POST',
      body: alertBody(),
    })
    if (isGuest.value) {
      if (res.pushToken) {
        guestPushToken.value = res.pushToken
        window.localStorage.setItem(`dr_push_token_${slug.value}`, res.pushToken)
      } else if (!pushAlertOn.value) {
        clearGuestPush()
      }
      await load()
    } else {
      await load()
    }
    saved.value = true
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}

function openSecret() {
  secretRotating.value = hook.value.signed
  secretValue.value = ''
  secretError.value = ''
  secretOpen.value = true
}

// Closing the dialog is the end of the secret: what it showed is dropped here
// rather than kept for a second look. Making another one is the only way back.
function closeSecret() {
  secretOpen.value = false
  secretValue.value = ''
  secretError.value = ''
}

async function generateSecret() {
  if (
    hookProblem.value ||
    slackProblem.value ||
    discordProblem.value ||
    teamsProblem.value ||
    larkProblem.value ||
    ntfyProblem.value ||
    !callsOn.value
  )
    return

  secretBusy.value = true
  secretError.value = ''

  try {
    const res = await $fetch<SaveAnswer>(`/api/v1/vendors/${slug.value}/alerts`, {
      method: 'POST',
      body: alertBody(true),
    })
    if (!res.webhookSecret) {
      secretError.value = 'the site made no secret. Try again.'
      return
    }
    secretValue.value = res.webhookSecret
    await load()
    saved.value = true
  } catch (err) {
    secretError.value = apiError(err, 'Could not make a signing secret.')
  } finally {
    secretBusy.value = false
  }
}

// The switch says the way is working, so it is on when nothing is paused.
// Pausing is a change of its own rather than part of the save, so it goes out as
// soon as the switch moves, and the switch is put back where it was if the
// request is refused. It is deliberately not a whole reload: what is typed in the
// fields and not saved yet stays where it is.
async function setPaused(way: Way, event: Event) {
  const current = state.value
  if (!current) return

  const box = event.target as HTMLInputElement
  const on = box.checked
  pausing.value = way
  error.value = ''

  try {
    await $fetch(`/api/v1/vendors/${slug.value}/alerts/pause`, {
      method: 'POST',
      body: { kind: way, paused: !on },
    })
    if (way === 'email') current.emailPaused = !on
    else if (way === 'webhook') current.webhookPaused = !on
    else if (way === 'telegram') current.telegramPaused = !on
    else if (way === 'slack') current.slackPaused = !on
    else if (way === 'discord') current.discordPaused = !on
    else if (way === 'teams') current.teamsPaused = !on
    else if (way === 'lark') current.larkPaused = !on
    else if (way === 'ntfy') current.ntfyPaused = !on
  } catch (err) {
    error.value = apiError(err)
    box.checked = !on
  } finally {
    pausing.value = ''
  }
}

// A test call goes out with what the page is holding, saved or not, so a webhook
// can be checked before it is relied on. What comes back is what the far end
// said, which is shown as it arrived.
async function tryWebhook() {
  if (hookProblem.value) return

  testing.value = true
  testResult.value = null
  error.value = ''

  try {
    testResult.value = await $fetch<{ status: number | null; response: string; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/test`,
      {
        method: 'POST',
        body: {
          url: hook.value.url.trim(),
          method: hook.value.method,
          headers: hook.value.headers,
          auth: hook.value.auth,
        },
      },
    )
    await refreshCalls()
  } catch (err) {
    // A refusal is shown in the answer box beside the button rather than in the
    // banner at the top of the page, which is off screen from down here.
    testResult.value = {
      status: null,
      response: '',
      error: apiError(err, 'The call could not be made.'),
    }
  } finally {
    testing.value = false
  }
}

// A message is sent to the chat the page is holding, saved or not, so a chat can
// be checked before it is relied on. What comes back is whether it arrived, and
// what the chat service said when it did not.
async function tryTelegram() {
  if (!chat.value.trim()) return

  trying.value = true
  testAnswer.value = null
  error.value = ''

  try {
    testAnswer.value = await $fetch<{ ok: boolean; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/telegram/test`,
      {
        method: 'POST',
        body: { chatId: chat.value.trim(), botToken: botToken.value.trim() },
      },
    )
  } catch (err) {
    // A refusal is shown in the answer box beside the button rather than in the
    // banner at the top of the page, which is off screen from down here.
    testAnswer.value = { ok: false, error: apiError(err, 'The message could not be sent.') }
  } finally {
    trying.value = false
  }
}

// A message is sent to the Slack channel the page is holding, saved or not, so a
// channel can be checked before it is relied on. What comes back is whether it
// arrived, and what Slack said when it did not.
async function trySlack() {
  if (!slackOn.value && !savedSlack.value) return

  slackTrying.value = true
  slackAnswer.value = null
  error.value = ''

  try {
    slackAnswer.value = await $fetch<{ ok: boolean; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/slack/test`,
      {
        method: 'POST',
        body: { url: slackURL.value.trim() },
      },
    )
  } catch (err) {
    // A refusal is shown in the answer box beside the button rather than in the
    // banner at the top of the page, which is off screen from down here.
    slackAnswer.value = { ok: false, error: apiError(err, 'The message could not be sent.') }
  } finally {
    slackTrying.value = false
  }
}

// A message is sent to the Discord channel the page is holding, saved or not, so
// a channel can be checked before it is relied on. What comes back is whether it
// arrived, and what Discord said when it did not.
async function tryDiscord() {
  if (!discordOn.value && !savedDiscord.value) return

  discordTrying.value = true
  discordAnswer.value = null
  error.value = ''

  try {
    discordAnswer.value = await $fetch<{ ok: boolean; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/discord/test`,
      {
        method: 'POST',
        body: { url: discordURL.value.trim() },
      },
    )
  } catch (err) {
    // A refusal is shown in the answer box beside the button rather than in the
    // banner at the top of the page, which is off screen from down here.
    discordAnswer.value = { ok: false, error: apiError(err, 'The message could not be sent.') }
  } finally {
    discordTrying.value = false
  }
}

// A card is sent to the Teams workflow the page is holding, saved or not, so a
// channel can be checked before it is relied on.
async function tryTeams() {
  if (!teamsOn.value && !savedTeams.value) return

  teamsTrying.value = true
  teamsAnswer.value = null
  error.value = ''

  try {
    teamsAnswer.value = await $fetch<{ ok: boolean; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/teams/test`,
      {
        method: 'POST',
        body: { url: teamsURL.value.trim() },
      },
    )
  } catch (err) {
    // A refusal is shown in the answer box beside the button rather than in the
    // banner at the top of the page, which is off screen from down here.
    teamsAnswer.value = { ok: false, error: apiError(err, 'The message could not be sent.') }
  } finally {
    teamsTrying.value = false
  }
}

// A message is sent to the Lark group the page is holding, saved or not, so a
// group can be checked before it is relied on. Lark answers with its own code
// when it refuses.
async function tryLark() {
  if (!larkOn.value && !savedLark.value) return

  larkTrying.value = true
  larkAnswer.value = null
  error.value = ''

  try {
    larkAnswer.value = await $fetch<{ ok: boolean; code: number; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/lark/test`,
      {
        method: 'POST',
        body: { url: larkURL.value.trim(), secret: larkSecret.value.trim() },
      },
    )
  } catch (err) {
    larkAnswer.value = {
      ok: false,
      code: 0,
      error: apiError(err, 'The message could not be sent.'),
    }
  } finally {
    larkTrying.value = false
  }
}

// A notification is published to the ntfy topic the page is holding, saved or
// not, so a topic can be checked before it is relied on.
async function tryNtfy() {
  if ((!ntfyOn.value && !savedNtfy.value) || ntfyProblem.value) return

  ntfyTrying.value = true
  ntfyAnswer.value = null
  error.value = ''

  try {
    ntfyAnswer.value = await $fetch<{ ok: boolean; error: string }>(
      `/api/v1/vendors/${slug.value}/alerts/ntfy/test`,
      {
        method: 'POST',
        body: { url: ntfyAddress.value, accessToken: ntfyToken.value.trim() },
      },
    )
  } catch (err) {
    ntfyAnswer.value = {
      ok: false,
      error: apiError(err, 'The notification could not be sent.'),
    }
  } finally {
    ntfyTrying.value = false
  }
}

// The sample body is meant to be pasted somewhere else, so the page hands it
// over as it is. The button says it was copied for a moment, then goes back to
// being pressable.
async function copySample() {
  error.value = ''

  try {
    await navigator.clipboard.writeText(sample.value)
    copied.value = true
    clearTimeout(copiedTimer)
    copiedTimer = setTimeout(() => {
      copied.value = false
    }, 2000)
  } catch {
    error.value = 'the body could not be copied. Select it and copy it by hand.'
  }
}

// A test writes itself down beside the calls that went out on their own, so the
// list under the button is read back rather than added to by hand.
async function refreshCalls() {
  try {
    const res = await $fetch<AlertState>(`/api/v1/vendors/${slug.value}/alerts`)
    if (state.value) state.value.calls = res.calls ?? []
    callPage.value = 1
  } catch {
    // The log is there to be helpful. Failing to read it is not worth an error
    // banner over the button that was just pressed.
  }
}
</script>

<template>
  <ClientOnly>
  <div>
    <div class="border-b border-base-300/70 bg-base-100/65">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav
          class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45"
          aria-label="Breadcrumb"
        >
          <ul class="flex items-center gap-1 whitespace-nowrap">
            <li>
              <NuxtLink
                to="/"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="activity" class="size-3.5" />Overview
              </NuxtLink>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li v-if="vendor?.group">
              <NuxtLink
                :to="`/groups/${vendor.group.slug}`"
                class="transition-colors hover:text-primary"
              >
                {{ vendor.group.name }}
              </NuxtLink>
            </li>
            <li v-else>
              <NuxtLink to="/services" class="transition-colors hover:text-primary">
                Services
              </NuxtLink>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li>
              <NuxtLink
                v-if="vendor"
                :to="`/${vendor.slug}`"
                class="transition-colors hover:text-primary"
              >
                {{ displayName }}
              </NuxtLink>
              <span v-else>Service</span>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li aria-current="page" class="font-medium text-base-content/70">Alerts</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-6 pb-16 sm:px-6 lg:px-8">
      <AlertBox v-if="vendorError" tone="error" title="Service unavailable" class="mt-2 mb-5">
        This service could not be loaded right now. The API may be restarting.
      </AlertBox>

      <template v-else-if="vendor">
        <AlertBox v-if="nothingArriving" tone="warning" title="No alerts are arriving" class="mt-2 mb-6">
          Every way of this alert is paused, so nothing is arriving. Use the switch beside a
          channel to start it again.
        </AlertBox>

        <AlertBox v-if="error" tone="error" title="Something went wrong" class="mt-2 mb-6">
          {{ error }}
        </AlertBox>

        <!-- Service context header -->
        <div class="min-w-0">
          <NuxtLink
            :to="`/${vendor.slug}`"
            class="inline-flex items-center gap-1.5 text-xs font-semibold text-base-content/50 transition-colors hover:text-primary"
          >
            Back to {{ displayName }}
          </NuxtLink>
          <div class="mt-4 flex flex-col gap-3.5 sm:flex-row sm:items-start sm:gap-4">
            <VendorLogo :src="vendor.logoUrl" :name="displayName" :size="56" />
            <div class="min-w-0 flex-1">
              <h1
                class="text-[1.85rem] leading-[1.12] font-bold tracking-[-0.03em] sm:text-4xl"
              >
                Alerts for {{ displayName }}
                <span
                  v-if="region"
                  class="ml-1.5 inline-flex items-center rounded-md bg-base-200 px-2 py-0.5 align-middle font-mono text-xs font-semibold text-base-content/55 sm:text-sm"
                >
                  {{ region }}
                </span>
              </h1>
              <p
                class="mt-2 flex flex-col items-start gap-1 text-sm text-base-content/50 sm:flex-row sm:flex-wrap sm:items-center sm:gap-x-2.5 sm:gap-y-1"
              >
                <template v-if="vendor.group">
                  <span>
                    by
                    <NuxtLink
                      :to="`/groups/${vendor.group.slug}`"
                      class="font-medium text-base-content/75 hover:text-primary"
                    >
                      {{ vendor.group.name }}
                    </NuxtLink>
                  </span>
                  <span class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block" />
                </template>
                <template v-else-if="isMonitor">
                  <span>User monitor</span>
                  <span class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block" />
                </template>
                <template v-else-if="vendor.category">
                  <span class="capitalize">{{ vendor.category }}</span>
                  <span class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block" />
                </template>
                <span>{{ componentTotal }} components</span>
                <template v-if="sourceLabel && !isMonitor">
                  <span class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block" />
                  <span>
                    Source:
                    <a
                      :href="vendor.url"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex items-center gap-1 font-medium text-base-content/70 hover:text-primary"
                    >
                      {{ sourceLabel }}
                    </a>
                  </span>
                </template>
              </p>
            </div>
          </div>
          <p
            class="mt-3 text-sm leading-relaxed text-base-content/55 sm:pl-[4.5rem]"
          >
            <template v-if="isGuest">
              One alert per service, delivered by email: pick status changes, incidents, or both.
              Sign in to add web push, webhook, Telegram, Slack, Discord, Teams, Lark or ntfy
              channels and pick components. RSS and JSON feeds are public and need no account.
            </template>
            <template v-else>
              One alert per service, delivered by email, web push, webhook, Telegram, Slack, Discord,
              Teams, Lark, ntfy or a mix of them. Choose status changes, incidents or both, and what
              they report on; a webhook always carries the whole service.
            </template>
          </p>
        </div>

        <div
          class="mt-8 grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_320px] xl:grid-cols-[minmax(0,1fr)_336px]"
        >
          <!-- Alert builder -->
          <div class="min-w-0">
            <section
              class="card overflow-hidden border border-base-300 bg-base-100 shadow-sm"
              aria-labelledby="how-arrives-title"
            >
              <div
                class="flex flex-col gap-3 border-b border-base-300/70 p-4 sm:flex-row sm:items-center sm:justify-between sm:px-5"
              >
                <div>
                  <h2 id="how-arrives-title" class="text-base font-bold tracking-tight">
                    How it arrives
                  </h2>
                  <p class="mt-0.5 text-xs text-base-content/45">
                    Pick a channel on the left, then set it up on the right. Saved to this alert
                    only.
                  </p>
                </div>
                <span
                  class="inline-flex items-center gap-1.5 text-[11px] font-medium text-base-content/40"
                >
                  <span class="live-dot"></span>
                  {{ state?.subscribed ? 'Alert saved' : 'Draft alert · not saved yet' }}
                </span>
              </div>

              <div class="grid gap-0 md:grid-cols-[14rem_minmax(0,1fr)]">
                <!-- Channel list -->
                <div class="border-b border-base-300/70 p-2 md:border-e md:border-b-0">
                  <nav
                    id="alert-ways"
                    class="flex flex-col gap-1"
                    aria-label="Alert channels"
                    role="tablist"
                    aria-orientation="vertical"
                  >
                    <template v-for="row in channelRows" :key="row.way">
                      <AlertWayRow
                        :label="row.label"
                        :icon="row.icon"
                        :active="way === row.way"
                        :on="row.on"
                        :paused="row.paused"
                        :busy="pausing === row.way"
                        :disabled="row.disabled"
                        @select="selectWay(row.way)"
                        @pause="row.way === 'push' ? togglePush($event.target.checked) : setPaused(row.way, $event)"
                      />
                    </template>

                    <div class="my-1 h-px bg-base-300/60" />
                    <AlertRssRow :active="way === 'rss'" @select="selectWay('rss')" />
                  </nav>

                  <div
                    class="mt-3 rounded-xl border border-base-300/70 bg-base-200/35 p-3 text-[11px] leading-relaxed text-base-content/50"
                  >
                    <p class="flex items-start gap-2">
                      <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0 text-primary" />
                      <span v-if="isGuest">
                        Guests can subscribe by email or browser push, or follow the RSS feed.
                        <NuxtLink :to="signInLink" class="font-semibold text-primary hover:underline">
                          Sign in
                        </NuxtLink>
                        for more channels and components.
                      </span>
                      <span v-else>
                        Each channel can be paused on its own without touching the others.
                      </span>
                    </p>
                  </div>
                </div>

                <!-- Channel panels -->
                <div class="min-w-0 p-4 sm:p-5">
                  <!-- EMAIL -->
                  <div
                    id="email"
                    v-show="way === 'email'"
                    class="alert-panel"
                    role="tabpanel"
                    aria-labelledby="tab-email"
                  >
                    <AlertWayHead
                      title="Email"
                      :on="savedEmail !== ''"
                      :paused="emailPaused"
                    >
                      An email each time something you pick changes status or reports an incident,
                      depending on what this alert covers. Every email carries a link that stops
                      them.
                    </AlertWayHead>

                    <form class="mt-4" novalidate @submit.prevent="save">
                      <div>
                        <label for="alert-email" class="mb-1.5 block text-sm font-medium">
                          Email address
                        </label>
                        <input
                          id="alert-email"
                          v-model="email"
                          type="email"
                          class="input h-11 w-full"
                          placeholder="you@example.com"
                          autocomplete="email"
                          aria-describedby="alert-email-hint"
                        >
                        <p id="alert-email-hint" class="mt-1.5 text-xs text-base-content/45">
                          <template v-if="isGuest">
                            Every email carries a link that stops the alert.
                          </template>
                          <template v-else>
                            Leave the address empty to stop the emails for good.
                          </template>
                        </p>
                      </div>

                      <ClientOnly>
                        <button
                          v-if="!emailsOn && accountEmail"
                          type="button"
                          class="mt-2 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
                          @click="email = accountEmail"
                        >
                          Use my account address ({{ accountEmail }})
                        </button>
                      </ClientOnly>

                      <div class="mt-5 overflow-hidden rounded-xl border border-base-300/80">
                        <div
                          class="flex flex-wrap items-center justify-between gap-2 border-b border-base-300/70 bg-base-200/40 px-4 py-3"
                        >
                          <span class="text-sm font-semibold">What to email about</span>
                          <StatusBadge :status="vendor.status" />
                        </div>
                        <div class="p-3">
                          <AlertTargets
                            v-model:whole="whole"
                            v-model:picked="picked"
                            :slug="slug"
                            :name="displayName"
                            :status="vendor.status"
                            :components="vendor.componentsList ?? []"
                            :guest="isGuest"
                          />
                          <AlertEvents
                            v-model:events="events"
                            :supports-incidents="supportsIncidents"
                            :component-only="componentOnly"
                          />
                        </div>
                      </div>

                      <AlertSaveBar
                        :busy="busy"
                        :saved="saved"
                        :disabled="saveDisabled"
                        :hint="saveHint"
                        @save="save"
                      />
                    </form>

                    <AlertBox
                      v-if="saved"
                      tone="success"
                      role="status"
                      :title="`Alert saved for ${serviceFullName(vendor)}`"
                      class="mt-4"
                    >
                      <template v-if="emailsOn">
                        Email alerts will go to
                        <span class="font-semibold">{{ email }}</span>. Every email carries a
                        link that stops them.
                      </template>
                      <template v-else>
                        The changes to this alert have been saved.
                      </template>
                    </AlertBox>
                  </div>

                  <!-- PUSH -->
                  <div
                    id="push"
                    v-show="way === 'push'"
                    class="alert-panel"
                    role="tabpanel"
                    aria-labelledby="tab-push"
                  >
                    <AlertWayHead
                      title="Web Push"
                      :on="pushConfigured"
                      :paused="pushPaused"
                    >
                      A browser notification on your phone or desktop whenever something you pick
                      changes status or reports an incident, even when DownRadar is closed.
                    </AlertWayHead>

                    <PushDevices
                      ref="pushDevicesRef"
                      :push="pushPanelOn"
                      :enabled="pushEnabledValue"
                      :public-key="pushPublicKeyValue"
                      :slug="slug"
                      :guest="isGuest"
                      :token="guestPushToken"
                      :disabled="pushBusy || pausing === 'push'"
                      @update:push="togglePush"
                      @subscription="onPushSubscription"
                      @cleared="clearGuestPush"
                    />

                    <div class="mt-4 overflow-hidden rounded-xl border border-base-300/70">
                      <div
                        class="flex flex-wrap items-center justify-between gap-2 border-b border-base-300/70 bg-base-200/40 px-4 py-3"
                      >
                        <span class="text-sm font-semibold">What to push about</span>
                        <StatusBadge :status="vendor.status" />
                      </div>
                      <div class="p-3">
                        <AlertTargets
                          v-model:whole="whole"
                          v-model:picked="picked"
                          :slug="slug"
                          :name="displayName"
                          :status="vendor.status"
                          :components="vendor.componentsList ?? []"
                          :guest="isGuest"
                        />
                        <AlertEvents
                          v-model:events="events"
                          :supports-incidents="supportsIncidents"
                          :component-only="componentOnly"
                        />
                      </div>
                    </div>

                    <div
                      v-if="pushDelivery?.attemptAt"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <template v-if="pushDelivery.error">
                        <p class="text-sm font-medium text-error">
                          Last delivery failed <LiveAgo :at="pushDelivery.attemptAt" />
                        </p>
                        <p class="mt-1 text-xs break-words text-error">
                          {{ errorSentence(pushDelivery.error) }}
                        </p>
                      </template>
                      <p v-else class="flex items-center gap-1 text-sm">
                        <span class="font-medium text-success">Last delivered</span>
                        <LiveAgo :at="pushDelivery.successAt ?? pushDelivery.attemptAt" />
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- WEBHOOK -->
                  <div
                    id="webhook"
                    v-show="way === 'webhook'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-webhook"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Webhook" />
                    <AlertWayHead
                      title="Webhook"
                      :on="savedWebhook !== ''"
                      :paused="webhookPaused"
                    >
                      A call is made each time something this alert covers happens: a status change
                      or an incident event, depending on the events chosen above.
                    </AlertWayHead>

                    <div
                      class="tabs tabs-bordered mt-4 w-full overflow-x-auto"
                      role="tablist"
                      aria-label="Webhook sections"
                    >
                      <button
                        id="webhook-tab-alert"
                        type="button"
                        role="tab"
                        class="tab whitespace-nowrap"
                        :class="{ 'tab-active': webhookTab === 'alert' }"
                        :aria-selected="webhookTab === 'alert'"
                        aria-controls="webhook-panel-alert"
                        @click="webhookTab = 'alert'"
                      >
                        Alert
                      </button>
                      <button
                        id="webhook-tab-sample"
                        type="button"
                        role="tab"
                        class="tab whitespace-nowrap"
                        :class="{ 'tab-active': webhookTab === 'sample' }"
                        :aria-selected="webhookTab === 'sample'"
                        aria-controls="webhook-panel-sample"
                        @click="webhookTab = 'sample'"
                      >
                        Sample response
                      </button>
                      <button
                        id="webhook-tab-log"
                        type="button"
                        role="tab"
                        class="tab whitespace-nowrap"
                        :class="{ 'tab-active': webhookTab === 'log' }"
                        :aria-selected="webhookTab === 'log'"
                        aria-controls="webhook-panel-log"
                        @click="webhookTab = 'log'"
                      >
                        Webhook log
                        <span v-if="calls.length" class="tab-count-badge">{{ calls.length }}</span>
                      </button>
                    </div>

                    <div
                      v-show="webhookTab === 'alert'"
                      id="webhook-panel-alert"
                      role="tabpanel"
                      aria-labelledby="webhook-tab-alert"
                      class="mt-4"
                    >
                      <fieldset class="min-w-0 rounded-xl border border-base-300/80 p-4">
                        <legend class="px-1 text-sm font-semibold">Where and how it calls</legend>
                        <div class="join w-full">
                          <input
                            v-model="hook.url"
                            type="url"
                            placeholder="https://example.com/hooks/downradar"
                            aria-label="Webhook URL"
                            class="input join-item min-w-0 flex-1 text-sm"
                          >
                          <select
                            v-model="hook.method"
                            aria-label="Method"
                            class="select join-item w-24 text-sm sm:w-28"
                          >
                            <option>POST</option>
                            <option>PUT</option>
                            <option>PATCH</option>
                          </select>
                        </div>
                        <p v-if="hookProblem" class="mt-2 text-xs text-error">{{ hookProblem }}</p>
                        <p class="mt-2 text-xs text-base-content/45">
                          Leave the URL empty to stop the calls for good.
                        </p>

                        <p class="mt-4 text-sm font-medium">Authentication</p>
                        <div class="mt-2 flex flex-col gap-2">
                          <label
                            class="flex cursor-pointer items-start gap-3 rounded-xl border p-3"
                            :class="
                              hook.auth === 'standard'
                                ? 'border-primary bg-primary/4'
                                : 'border-base-300'
                            "
                          >
                            <input
                              v-model="hook.auth"
                              type="radio"
                              value="standard"
                              class="radio radio-sm radio-primary mt-0.5"
                            >
                            <span class="text-sm">
                              <span class="font-medium">Standard (Recommended)</span>
                              <span
                                class="mt-0.5 block text-xs leading-relaxed text-base-content/55"
                              >
                                Every call carries a signature made with a secret only you and this
                                site know, so your end can tell a real call from anything else that
                                finds its way there. Read the
                                <a
                                  class="font-medium text-primary hover:underline"
                                  href="https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md"
                                  target="_blank"
                                  rel="noreferrer"
                                  >specification</a
                                >.
                              </span>
                            </span>
                          </label>
                          <label
                            class="flex cursor-pointer items-start gap-3 rounded-xl border p-3"
                            :class="
                              hook.auth === 'custom'
                                ? 'border-primary bg-primary/4'
                                : 'border-base-300'
                            "
                          >
                            <input
                              v-model="hook.auth"
                              type="radio"
                              value="custom"
                              class="radio radio-sm mt-0.5"
                            >
                            <span class="text-sm">
                              <span class="font-medium">Custom headers</span>
                              <span
                                class="mt-0.5 block text-xs leading-relaxed text-base-content/55"
                              >
                                Only the headers below are sent, for a service that takes a static
                                header or a URL and cannot be changed to check a signature.
                              </span>
                            </span>
                          </label>
                        </div>

                        <div
                          v-if="hook.auth === 'standard'"
                          class="mt-3 rounded-xl border border-base-300/80 p-3"
                        >
                          <div class="flex flex-wrap items-center justify-between gap-3">
                            <div class="min-w-0">
                              <p class="text-sm font-medium">Signing secret</p>
                              <p class="text-xs text-base-content/50">
                                <template v-if="hook.signed">
                                  A secret is set. Every call is signed with it.
                                </template>
                                <template v-else>
                                  No secret yet. One is needed before a signed call can go out.
                                </template>
                              </p>
                            </div>
                            <button
                              type="button"
                              class="btn btn-outline btn-sm border-base-300 bg-base-100"
                              :disabled="!callsOn || !!hookProblem"
                              @click="openSecret"
                            >
                              {{ hook.signed ? 'Regenerate secret' : 'Generate secret' }}
                            </button>
                          </div>
                          <p v-if="!callsOn" class="mt-2 text-xs text-base-content/50">
                            Fill in the URL first: the secret is saved with the webhook.
                          </p>
                        </div>

                        <details
                          v-if="hook.auth === 'standard'"
                          class="mt-3 rounded-xl border border-base-300/80"
                        >
                          <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                            What a signed call adds
                          </summary>
                          <div class="border-t border-base-300/70 px-4 py-3">
                            <p class="text-xs leading-relaxed text-base-content/55">
                              Three headers beside your own. The signature is HMAC-SHA256 over the
                              id, the timestamp and the body, keyed with the signing secret.
                            </p>
                            <pre
                              class="mt-2 overflow-x-auto rounded-lg bg-base-200 p-3 text-[11px] leading-relaxed"
                            >webhook-id: msg_2KWPBgLlAfxdpx2AI54pPJ85f4W
webhook-timestamp: 1674087231
webhook-signature: v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=</pre>
                          </div>
                        </details>
                      </fieldset>

                      <fieldset class="mt-4 min-w-0 rounded-xl border border-base-300/80 p-4">
                        <legend class="px-1 text-sm font-semibold">Headers</legend>
                        <p class="text-xs leading-relaxed text-base-content/55">
                          <template v-if="hook.auth === 'standard'">
                            The signature is what proves a call is ours, so nothing is added here.
                            Write whatever the service asks for, such as a key of its own.
                          </template>
                          <template v-else>
                            Nothing signs a call in this mode, so these are what your end can check.
                            Write a key of your own if the service needs one.
                          </template>
                        </p>

                        <div class="mt-3">
                          <AlertFieldList
                            v-model="hook.headers"
                            label="Headers"
                            name-placeholder="X-Name"
                            value-placeholder="value"
                            add-label="Add header"
                            :show-label="false"
                          />
                        </div>

                        <details class="mt-3 rounded-xl border border-base-300/80">
                          <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                            Header placeholders
                          </summary>
                          <div class="border-t border-base-300/70 px-4 py-3">
                            <p class="text-xs leading-relaxed text-base-content/55">
                              A header value can carry these, which are filled in with what changed
                              before the call is sent.
                            </p>
                            <ul class="mt-2 space-y-1 text-xs text-base-content/55">
                              <li v-for="hint in placeholderHint" :key="hint.token">
                                <code class="rounded bg-base-200 px-1">{{ hint.token }}</code>
                                {{ hint.says }}
                              </li>
                            </ul>
                          </div>
                        </details>
                      </fieldset>

                      <div class="mt-4 flex flex-wrap items-center gap-3">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
                          :disabled="testing || !callsOn || !!hookProblem"
                          @click="tryWebhook"
                        >
                          <span v-if="testing" class="loading loading-spinner loading-xs" />
                          <AppIcon v-else name="zap" class="size-3.5" />
                          Send a test call
                        </button>
                        <span v-if="!testResult" class="text-xs text-base-content/45">
                          <template v-if="hookProblem">The URL above has to be fixed first.</template>
                          <template v-else-if="callsOn">
                            Uses the URL, method and headers above, saved or not, with a made-up
                            change in it.
                          </template>
                          <template v-else>A call needs a URL above.</template>
                        </span>
                      </div>

                      <div
                        v-if="testResult"
                        class="mt-3 min-w-0 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                      >
                        <p class="flex flex-wrap items-center gap-2 text-sm">
                          <span class="font-medium">What the far end answered</span>
                          <span class="badge badge-soft badge-sm" :class="statusClass(testResult.status)">
                            {{ testResult.status ?? 'no answer' }}
                          </span>
                        </p>
                        <p v-if="testResult.error" class="mt-2 text-xs text-error">
                          {{ errorSentence(testResult.error) }}
                        </p>
                        <pre
                          v-if="testResult.response"
                          class="mt-2 max-h-48 overflow-auto rounded-lg bg-base-100 p-2.5 text-[11px] whitespace-pre-wrap text-base-content/65 break-all"
                        >{{ testResult.response }}</pre>
                        <p v-else-if="!testResult.error" class="mt-2 text-xs text-base-content/50">
                          It answered with nothing.
                        </p>
                      </div>
                    </div>

                    <div
                      v-show="webhookTab === 'sample'"
                      id="webhook-panel-sample"
                      role="tabpanel"
                      aria-labelledby="webhook-tab-sample"
                      class="mt-4"
                    >
                      <div class="flex flex-wrap items-start justify-between gap-4">
                        <div class="min-w-0 max-w-2xl">
                          <p class="text-sm font-medium">Response body</p>
                          <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                            Every call has this shape, so a receiver can read the first one and
                            know the rest. The statuses are the names this site stores them as.
                          </p>
                        </div>
                        <button
                          type="button"
                          class="btn btn-outline btn-sm h-9 shrink-0 gap-1.5 border-base-300 bg-base-100"
                          @click="copySample"
                        >
                          <AppIcon name="copy" class="size-3.5" />
                          {{ copied ? 'Copied' : 'Copy body' }}
                        </button>
                      </div>
                      <div class="code-block mt-3">
                        <div class="code-block-head">
                          <span>json · POST</span><span>application/json</span>
                        </div>
                        <pre><code>{{ sample }}</code></pre>
                      </div>
                    </div>

                    <div
                      v-show="webhookTab === 'log'"
                      id="webhook-panel-log"
                      role="tabpanel"
                      aria-labelledby="webhook-tab-log"
                      class="mt-4"
                    >
                      <div
                        v-if="!calls.length"
                        class="rounded-xl border border-base-300/80 p-4 text-sm text-base-content/55"
                      >
                        No calls yet. Send a test call from the Alert tab to see what your end
                        answers.
                      </div>
                      <template v-else>
                        <div class="flex flex-wrap items-center justify-between gap-3">
                          <h4 class="text-sm font-medium">Recent calls</h4>
                          <span class="text-xs text-base-content/40">newest first, 20 per page</span>
                        </div>
                        <ul
                          class="mt-2 divide-y divide-base-300/60 rounded-xl border border-base-300/80"
                        >
                          <li v-for="call in pagedCalls" :key="call.id" class="min-w-0 p-3">
                            <div class="flex flex-wrap items-center gap-2 text-xs">
                              <span class="badge badge-soft badge-xs" :class="statusClass(call.status)">
                                {{ call.status ?? 'no answer' }}
                              </span>
                              <span class="font-medium">{{ call.method }}</span>
                              <span class="text-base-content/40"><LocalTime :at="call.createdAt" /></span>
                              <span v-if="call.kind === 'test'" class="badge badge-soft badge-secondary badge-xs">
                                test
                              </span>
                            </div>
                            <p v-if="call.error" class="mt-1.5 text-xs text-error">
                              {{ errorSentence(call.error) }}
                            </p>
                            <pre
                              v-if="call.response"
                              class="mt-1.5 max-h-32 overflow-auto rounded-lg bg-base-200 p-2 text-[11px] whitespace-pre-wrap text-base-content/60 break-all"
                            >{{ call.response }}</pre>
                          </li>
                        </ul>
                        <div
                          v-if="callPages > 1"
                          class="mt-3 flex flex-wrap items-center justify-between gap-3"
                        >
                          <button
                            type="button"
                            class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100"
                            :disabled="currentCallPage <= 1"
                            @click="callPage = currentCallPage - 1"
                          >
                            Previous
                          </button>
                          <span class="text-xs text-base-content/45">
                            Page {{ currentCallPage }} of {{ callPages }}
                          </span>
                          <button
                            type="button"
                            class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100"
                            :disabled="currentCallPage >= callPages"
                            @click="callPage = currentCallPage + 1"
                          >
                            Next
                          </button>
                        </div>
                      </template>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- TELEGRAM -->
                  <div
                    id="telegram"
                    v-show="way === 'telegram'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-telegram"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Telegram" />
                    <AlertWayHead
                      title="Telegram"
                      :on="savedTelegram !== ''"
                      :paused="telegramPaused"
                    >
                      A message in a chat each time something you pick changes status or reports an
                      incident.
                    </AlertWayHead>

                    <template v-if="telegramEnabled">
                      <details class="mt-3 rounded-xl border border-base-300/80">
                        <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                          How to make a bot
                        </summary>
                        <div class="border-t border-base-300/70 px-4 py-3">
                          <ol
                            class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                          >
                            <li>
                              Make a bot of your own with
                              <span class="font-medium text-base-content/70">@BotFather</span> in
                              Telegram, then paste the token it gives you here.
                            </li>
                            <li>
                              Press Start on that bot, since a bot can only message a chat that
                              started it.
                            </li>
                            <li>
                              Get the chat's number from
                              <span class="font-medium text-base-content/70">@userinfobot</span>.
                              For a group, add your bot to the group first.
                            </li>
                          </ol>
                        </div>
                      </details>

                      <div class="mt-3 grid gap-3 sm:grid-cols-2">
                        <PasswordInput
                          v-model="botToken"
                          label="Bot token"
                          secret="bot token"
                          autocomplete="off"
                          placeholder="123456789:AAH..."
                        >
                          <p class="mt-1.5 text-[11px] text-base-content/45">
                            Kept with this alert; only you can see it.
                          </p>
                        </PasswordInput>
                        <div>
                          <label for="tg-chat" class="mb-1.5 block text-sm font-medium">
                            Chat id
                          </label>
                          <input
                            id="tg-chat"
                            v-model="chat"
                            type="text"
                            class="input h-10 w-full text-sm"
                            placeholder="123456789 or -1001234567890"
                            autocomplete="off"
                          >
                          <p class="mt-1.5 text-[11px] text-base-content/45">
                            Leave empty to stop messages for good.
                          </p>
                        </div>
                      </div>

                      <div class="mt-3 flex flex-wrap items-center gap-3">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                          :disabled="trying || !chat.trim() || !botToken.trim()"
                          @click="tryTelegram"
                        >
                          <span v-if="trying" class="loading loading-spinner loading-xs" />
                          Send a test message
                        </button>
                        <span v-if="!testAnswer" class="text-xs text-base-content/45">
                          A message goes to this chat now, saved or not.
                        </span>
                      </div>

                      <div
                        v-if="testAnswer"
                        class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                      >
                        <p class="flex flex-wrap items-center gap-2 text-sm">
                          <span class="font-medium">What Telegram answered</span>
                          <span
                            class="badge badge-soft badge-sm"
                            :class="testAnswer.ok ? 'badge-success' : 'badge-error'"
                          >
                            {{ testAnswer.ok ? 'delivered' : 'refused' }}
                          </span>
                        </p>
                        <p v-if="testAnswer.error" class="mt-2 text-xs text-error">
                          {{ errorSentence(testAnswer.error) }}
                        </p>
                        <p v-else class="mt-1 text-xs text-base-content/55">
                          The message arrived in that chat.
                        </p>
                      </div>
                    </template>

                    <p v-else class="mt-3 text-sm text-base-content/55">
                      Telegram is not available right now, so there is nowhere for a message to go.
                      Try again later.
                    </p>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- SLACK -->
                  <div
                    id="slack"
                    v-show="way === 'slack'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-slack"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Slack" />
                    <AlertWayHead
                      title="Slack"
                      :on="savedSlack !== ''"
                      :paused="slackPaused"
                    >
                      A message in a Slack channel each time something you pick changes status or
                      reports an incident.
                    </AlertWayHead>

                    <AlertBox
                      v-if="slackNotice"
                      :tone="slackNotice.ok ? 'success' : 'error'"
                      :role="slackNotice.ok ? 'status' : 'alert'"
                      :title="slackNotice.ok ? 'Slack is connected' : 'Slack could not be updated'"
                      class="mt-4"
                    >
                      {{ slackNotice.text }}
                    </AlertBox>

                    <div
                      class="mt-4 flex flex-wrap items-center gap-3 rounded-xl border border-base-300/80 p-4"
                    >
                      <p class="min-w-0 text-sm text-base-content/55">
                        <template v-if="slackChannel">
                          Connected to <span class="font-medium text-base-content/75">{{ slackChannel }}</span>.
                          Connect again to move it.
                        </template>
                        <template v-else>
                          Connect a workspace to pick a channel in one click, or paste an incoming
                          webhook URL below.
                        </template>
                      </p>
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
                          :disabled="!slackEnabled || slackNothingToPost || busy"
                          @click="connectSlack"
                        >
                          <ChannelIcon kind="slack" class="size-4 shrink-0" />
                          {{ slackChannel ? 'Change channel' : 'Add to Slack' }}
                        </button>
                        <button
                          v-if="slackChannel"
                          type="button"
                          class="btn btn-text btn-sm text-error"
                          :disabled="disconnecting || busy"
                          @click="disconnectSlack"
                        >
                          <span v-if="disconnecting" class="loading loading-spinner loading-xs" />
                          Disconnect
                        </button>
                      </div>
                    </div>
                    <p v-if="!slackEnabled" class="mt-2 text-xs text-base-content/50">
                      Signing in to Slack is not set up on this site. Paste a webhook URL below.
                    </p>
                    <p v-else-if="slackNothingToPost" class="mt-2 text-xs text-error">
                      Pick the whole service or a component first.
                    </p>

                    <details class="mt-3 rounded-xl border border-base-300/80">
                      <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                        How to make a webhook
                      </summary>
                      <div class="border-t border-base-300/70 px-4 py-3">
                        <ol
                          class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                        >
                          <li>
                            Open
                            <a
                              href="https://api.slack.com/apps"
                              class="font-medium text-primary hover:underline"
                              target="_blank"
                              rel="noopener"
                            >api.slack.com/apps</a>
                            and create an app from scratch.
                          </li>
                          <li>In the app, open Incoming Webhooks and switch it on.</li>
                          <li>
                            Add a webhook to the workspace, pick the channel, then copy the URL
                            here.
                          </li>
                        </ol>
                      </div>
                    </details>

                    <template v-if="!slackChannel">
                      <div class="mt-3">
                        <PasswordInput
                          v-model="slackURL"
                          label="Webhook URL"
                          secret="webhook URL"
                          autocomplete="off"
                          placeholder="https://hooks.slack.com/services/..."
                        >
                          <p v-if="slackProblem" class="mt-2 text-xs text-error">{{ slackProblem }}</p>
                          <p class="mt-1.5 text-[11px] text-base-content/45">
                            Kept with this alert and shown masked. Leave empty to stop messages for
                            good.
                          </p>
                        </PasswordInput>
                      </div>
                    </template>

                    <div class="mt-3 flex flex-wrap items-center gap-3">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        :disabled="slackTrying || (!slackOn && !savedSlack) || !!slackProblem"
                        @click="trySlack"
                      >
                        <span v-if="slackTrying" class="loading loading-spinner loading-xs" />
                        Send a test message
                      </button>
                      <span v-if="!slackAnswer" class="text-xs text-base-content/45">
                        A message goes to this channel now, saved or not.
                      </span>
                    </div>

                    <div
                      v-if="slackAnswer"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <p class="flex flex-wrap items-center gap-2 text-sm">
                        <span class="font-medium">What Slack answered</span>
                        <span
                          class="badge badge-soft badge-sm"
                          :class="slackAnswer.ok ? 'badge-success' : 'badge-error'"
                        >
                          {{ slackAnswer.ok ? 'delivered' : 'refused' }}
                        </span>
                      </p>
                      <p v-if="slackAnswer.error" class="mt-2 text-xs text-error">
                        {{ errorSentence(slackAnswer.error) }}
                      </p>
                      <p v-else class="mt-1 text-xs text-base-content/55">
                        The message arrived in that channel.
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- DISCORD -->
                  <div
                    id="discord"
                    v-show="way === 'discord'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-discord"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Discord" />
                    <AlertWayHead
                      title="Discord"
                      :on="savedDiscord !== ''"
                      :paused="discordPaused"
                    >
                      A post in a Discord channel whenever something you pick changes status or
                      reports an incident.
                    </AlertWayHead>

                    <AlertBox
                      v-if="discordNotice"
                      :tone="discordNotice.ok ? 'success' : 'error'"
                      :role="discordNotice.ok ? 'status' : 'alert'"
                      :title="discordNotice.ok ? 'Discord is connected' : 'Discord could not be updated'"
                      class="mt-4"
                    >
                      {{ discordNotice.text }}
                    </AlertBox>

                    <div
                      class="mt-4 flex flex-wrap items-center gap-3 rounded-xl border border-base-300/80 p-4"
                    >
                      <p class="min-w-0 text-sm text-base-content/55">
                        <template v-if="discordChannel">
                          Connected to <span class="font-medium text-base-content/75">Discord</span>.
                          Connect again to move it.
                        </template>
                        <template v-else>
                          Connect Discord to pick a channel, or paste an incoming webhook URL.
                        </template>
                      </p>
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
                          :disabled="!discordEnabled || discordNothingToPost || busy"
                          @click="connectDiscord"
                        >
                          <ChannelIcon kind="discord" class="size-4 shrink-0" />
                          {{ discordChannel ? 'Change channel' : 'Add to Discord' }}
                        </button>
                        <button
                          v-if="discordChannel"
                          type="button"
                          class="btn btn-text btn-sm text-error"
                          :disabled="discordDisconnecting || busy"
                          @click="disconnectDiscord"
                        >
                          <span
                            v-if="discordDisconnecting"
                            class="loading loading-spinner loading-xs"
                          />
                          Disconnect
                        </button>
                      </div>
                    </div>
                    <p v-if="!discordEnabled" class="mt-2 text-xs text-base-content/50">
                      Adding to Discord is not set up on this site. Paste a webhook URL below.
                    </p>
                    <p v-else-if="discordNothingToPost" class="mt-2 text-xs text-error">
                      Pick the whole service or a component first.
                    </p>

                    <details class="mt-3 rounded-xl border border-base-300/80">
                      <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                        How to make a webhook
                      </summary>
                      <div class="border-t border-base-300/70 px-4 py-3">
                        <ol
                          class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                        >
                          <li>
                            Open the channel's settings in Discord and choose
                            <span class="font-medium text-base-content/70">Integrations</span>.
                          </li>
                          <li>
                            Open <span class="font-medium text-base-content/70">Webhooks</span> and
                            press <span class="font-medium text-base-content/70">New Webhook</span>.
                          </li>
                          <li>Pick the channel, copy the webhook URL, and paste it here.</li>
                        </ol>
                      </div>
                    </details>

                    <template v-if="!discordChannel">
                      <div class="mt-3">
                        <PasswordInput
                          v-model="discordURL"
                          label="Webhook URL"
                          secret="webhook URL"
                          autocomplete="off"
                          placeholder="https://discord.com/api/webhooks/..."
                        >
                          <p v-if="discordProblem" class="mt-2 text-xs text-error">
                            {{ discordProblem }}
                          </p>
                          <p class="mt-1.5 text-[11px] text-base-content/45">
                            Kept with this alert and shown masked. Leave empty to stop messages for
                            good.
                          </p>
                        </PasswordInput>
                      </div>
                    </template>

                    <div class="mt-3 flex flex-wrap items-center gap-3">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        :disabled="discordTrying || (!discordOn && !savedDiscord) || !!discordProblem"
                        @click="tryDiscord"
                      >
                        <span v-if="discordTrying" class="loading loading-spinner loading-xs" />
                        Send a test message
                      </button>
                      <span v-if="!discordAnswer" class="text-xs text-base-content/45">
                        A message goes to this channel now, saved or not.
                      </span>
                    </div>

                    <div
                      v-if="discordAnswer"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <p class="flex flex-wrap items-center gap-2 text-sm">
                        <span class="font-medium">What Discord answered</span>
                        <span
                          class="badge badge-soft badge-sm"
                          :class="discordAnswer.ok ? 'badge-success' : 'badge-error'"
                        >
                          {{ discordAnswer.ok ? 'delivered' : 'refused' }}
                        </span>
                      </p>
                      <p v-if="discordAnswer.error" class="mt-2 text-xs text-error">
                        {{ errorSentence(discordAnswer.error) }}
                      </p>
                      <p v-else class="mt-1 text-xs text-base-content/55">
                        The message arrived in that channel.
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- TEAMS -->
                  <div
                    id="teams"
                    v-show="way === 'teams'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-teams"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Microsoft Teams" />
                    <AlertWayHead
                      title="Microsoft Teams"
                      :on="savedTeams !== ''"
                      :paused="teamsPaused"
                    >
                      A card in a Teams channel or chat whenever something you pick changes status
                      or reports an incident. Teams delivers it through a Workflows webhook; the old
                      Office 365 connectors are retired.
                    </AlertWayHead>

                    <details class="mt-3 rounded-xl border border-base-300/80">
                      <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                        How to make a Workflows webhook
                      </summary>
                      <div class="border-t border-base-300/70 px-4 py-3">
                        <ol
                          class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                        >
                          <li>Open the channel's More options (...) and choose Workflows.</li>
                          <li>Pick a template such as "Send webhook alerts to a channel".</li>
                          <li>Choose the channel, save, and copy the webhook URL.</li>
                        </ol>
                      </div>
                    </details>

                    <div class="mt-3">
                      <PasswordInput
                        v-model="teamsURL"
                        label="Webhook URL"
                        secret="webhook URL"
                        autocomplete="off"
                        placeholder="https://prod-....logic.azure.com/workflows/..."
                      >
                        <p v-if="teamsProblem" class="mt-2 text-xs text-error">{{ teamsProblem }}</p>
                        <p class="mt-1.5 text-[11px] text-base-content/45">
                          Kept with this alert and shown masked. Leave empty to stop the cards for
                          good.
                        </p>
                      </PasswordInput>
                    </div>

                    <div class="mt-3 flex flex-wrap items-center gap-3">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        :disabled="teamsTrying || (!teamsOn && !savedTeams) || !!teamsProblem"
                        @click="tryTeams"
                      >
                        <span v-if="teamsTrying" class="loading loading-spinner loading-xs" />
                        Send a test message
                      </button>
                      <span v-if="!teamsAnswer" class="text-xs text-base-content/45">
                        A card goes to this workflow now, saved or not.
                      </span>
                    </div>

                    <div
                      v-if="teamsAnswer"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <p class="flex flex-wrap items-center gap-2 text-sm">
                        <span class="font-medium">What Teams answered</span>
                        <span
                          class="badge badge-soft badge-sm"
                          :class="teamsAnswer.ok ? 'badge-success' : 'badge-error'"
                        >
                          {{ teamsAnswer.ok ? 'delivered' : 'refused' }}
                        </span>
                      </p>
                      <p v-if="teamsAnswer.error" class="mt-2 text-xs text-error">
                        {{ errorSentence(teamsAnswer.error) }}
                      </p>
                      <p v-else class="mt-1 text-xs text-base-content/55">
                        The card arrived in that channel or chat.
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- LARK -->
                  <div
                    id="lark"
                    v-show="way === 'lark'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-lark"
                  >
                    <AlertGuestLock v-if="isGuest" channel="Lark" />
                    <AlertWayHead
                      title="Lark"
                      :on="savedLark !== ''"
                      :paused="larkPaused"
                    >
                      A card in a Lark group whenever something you pick changes status or reports
                      an incident.
                    </AlertWayHead>

                    <details class="mt-3 rounded-xl border border-base-300/80">
                      <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                        How to make a custom bot
                      </summary>
                      <div class="border-t border-base-300/70 px-4 py-3">
                        <ol
                          class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                        >
                          <li>
                            In the Lark group, open Settings, then Bots, and add a
                            <span class="font-medium text-base-content/70">Custom Bot</span>.
                          </li>
                          <li>Copy the webhook URL the bot gives you and paste it here.</li>
                          <li>
                            If the bot uses signature verification, copy its secret too.
                          </li>
                        </ol>
                      </div>
                    </details>

                    <div class="mt-3 grid gap-3 sm:grid-cols-2">
                      <PasswordInput
                        v-model="larkURL"
                        label="Webhook URL"
                        secret="webhook URL"
                        autocomplete="off"
                        placeholder="https://open.larksuite.com/open-apis/bot/v2/hook/..."
                      >
                        <p v-if="larkProblem" class="mt-2 text-xs text-error">{{ larkProblem }}</p>
                      </PasswordInput>
                      <PasswordInput
                        v-model="larkSecret"
                        label="Signing secret"
                        secret="signing secret"
                        autocomplete="off"
                        placeholder="Only if the bot requires a signed request"
                      >
                        <p class="mt-1.5 text-[11px] text-base-content/45">
                          Optional. Kept with this alert and shown masked.
                        </p>
                      </PasswordInput>
                    </div>

                    <div class="mt-3 flex flex-wrap items-center gap-3">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        :disabled="larkTrying || (!larkOn && !savedLark) || !!larkProblem"
                        @click="tryLark"
                      >
                        <span v-if="larkTrying" class="loading loading-spinner loading-xs" />
                        Send a test message
                      </button>
                      <span v-if="!larkAnswer" class="text-xs text-base-content/45">
                        A message goes to this group now, saved or not.
                      </span>
                    </div>

                    <div
                      v-if="larkAnswer"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <p class="flex flex-wrap items-center gap-2 text-sm">
                        <span class="font-medium">What Lark answered</span>
                        <span
                          class="badge badge-soft badge-sm"
                          :class="larkAnswer.ok ? 'badge-success' : 'badge-error'"
                        >
                          {{ larkAnswer.ok ? 'delivered' : 'refused' }}
                        </span>
                        <span v-if="larkAnswer.code" class="badge badge-soft badge-secondary badge-sm">
                          code {{ larkAnswer.code }}
                        </span>
                      </p>
                      <p v-if="larkAnswer.error" class="mt-2 text-xs text-error">
                        {{ errorSentence(larkAnswer.error) }}
                      </p>
                      <p v-else class="mt-1 text-xs text-base-content/55">
                        The message arrived in that group.
                      </p>
                    </div>

                    <div
                      v-if="larkDelivery?.attemptAt"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <template v-if="larkDelivery.error">
                        <p class="text-sm font-medium text-error">
                          Last delivery failed <LiveAgo :at="larkDelivery.attemptAt" />
                        </p>
                        <p class="mt-1 text-xs break-words text-error">
                          {{ errorSentence(larkDelivery.error) }}
                        </p>
                      </template>
                      <p v-else class="flex items-center gap-1 text-sm">
                        <span class="font-medium text-success">Last delivered</span>
                        <LiveAgo :at="larkDelivery.successAt ?? larkDelivery.attemptAt" />
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- NTFY -->
                  <div
                    id="ntfy"
                    v-show="way === 'ntfy'"
                    class="alert-panel"
                    :class="{ 'guest-locked': isGuest }"
                    role="tabpanel"
                    aria-labelledby="tab-ntfy"
                  >
                    <AlertGuestLock v-if="isGuest" channel="ntfy" />
                    <AlertWayHead
                      title="ntfy"
                      :on="savedNtfy !== ''"
                      :paused="ntfyPaused"
                    >
                      A push notification on your phone whenever something you pick changes status
                      or reports an incident. No chat account is needed.
                    </AlertWayHead>

                    <details class="mt-3 rounded-xl border border-base-300/80">
                      <summary class="cursor-pointer px-4 py-3 text-sm font-medium">
                        How to set up ntfy
                      </summary>
                      <div class="border-t border-base-300/70 px-4 py-3">
                        <ol
                          class="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-base-content/55"
                        >
                          <li>Install the ntfy app on your phone, or open it in a browser.</li>
                          <li>Subscribe to a topic, or make one with a name only you know.</li>
                          <li>
                            Add a topic name after the address below. A name only you know is best.
                          </li>
                          <li>If the topic is protected, paste its access token too.</li>
                        </ol>
                      </div>
                    </details>

                    <div class="mt-3 grid gap-3 sm:grid-cols-2">
                      <div>
                        <label for="ntfy-url" class="mb-1.5 block text-sm font-medium">
                          Topic URL
                        </label>
                        <input
                          id="ntfy-url"
                          v-model="ntfyURL"
                          type="url"
                          inputmode="url"
                          autocomplete="off"
                          spellcheck="false"
                          class="input h-10 w-full text-sm"
                          placeholder="https://ntfy.sh/your-topic"
                          @focus="placeNtfyCursor"
                          @blur="normalizeNtfyURL"
                        >
                        <p v-if="ntfyProblem" class="mt-1.5 text-xs text-error">{{ ntfyProblem }}</p>
                        <p class="mt-1.5 text-[11px] text-base-content/45">
                          Add the topic at the end. Leave empty to stop notifications.
                        </p>
                      </div>
                      <PasswordInput
                        v-model="ntfyToken"
                        label="Access token"
                        secret="access token"
                        autocomplete="off"
                        placeholder="Only if the topic is protected"
                      >
                        <p class="mt-1.5 text-[11px] text-base-content/45">
                          Optional. Kept with this alert and shown masked.
                        </p>
                      </PasswordInput>
                    </div>

                    <div class="mt-3 flex flex-wrap items-center gap-3">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        :disabled="ntfyTrying || (!ntfyOn && !savedNtfy) || !!ntfyProblem"
                        @click="tryNtfy"
                      >
                        <span v-if="ntfyTrying" class="loading loading-spinner loading-xs" />
                        Send a test notification
                      </button>
                      <span v-if="!ntfyAnswer" class="text-xs text-base-content/45">
                        A notification goes to this topic now, saved or not.
                      </span>
                    </div>

                    <div
                      v-if="ntfyAnswer"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <p class="flex flex-wrap items-center gap-2 text-sm">
                        <span class="font-medium">What ntfy answered</span>
                        <span
                          class="badge badge-soft badge-sm"
                          :class="ntfyAnswer.ok ? 'badge-success' : 'badge-error'"
                        >
                          {{ ntfyAnswer.ok ? 'published' : 'refused' }}
                        </span>
                      </p>
                      <p v-if="ntfyAnswer.error" class="mt-2 text-xs text-error">
                        {{ errorSentence(ntfyAnswer.error) }}
                      </p>
                      <p v-else class="mt-1 text-xs text-base-content/55">
                        The notification was published to that topic.
                      </p>
                    </div>

                    <div
                      v-if="ntfyDelivery?.attemptAt"
                      class="mt-3 rounded-xl border border-base-300/80 bg-base-200/50 p-3"
                    >
                      <template v-if="ntfyDelivery.error">
                        <p class="text-sm font-medium text-error">
                          Last delivery failed <LiveAgo :at="ntfyDelivery.attemptAt" />
                        </p>
                        <p class="mt-1 text-xs break-words text-error">
                          {{ errorSentence(ntfyDelivery.error) }}
                        </p>
                      </template>
                      <p v-else class="flex items-center gap-1 text-sm">
                        <span class="font-medium text-success">Last delivered</span>
                        <LiveAgo :at="ntfyDelivery.successAt ?? ntfyDelivery.attemptAt" />
                      </p>
                    </div>

                    <AlertSaveBar
                      :busy="busy"
                      :saved="saved"
                      :disabled="saveDisabled"
                      :hint="saveHint"
                      @save="save"
                    />
                  </div>

                  <!-- RSS -->
                  <div
                    id="rss"
                    v-show="way === 'rss'"
                    class="alert-panel w-full"
                    role="tabpanel"
                    aria-labelledby="tab-rss"
                  >
                    <h3 class="text-base font-bold tracking-tight">RSS/JSON feed</h3>
                    <AlertFeed class="mt-1 w-full" :slug="slug" :name="displayName" />
                  </div>
                </div>
              </div>
            </section>

            <!-- How alerts work -->
            <section class="mt-5 grid gap-4 sm:grid-cols-3" aria-label="How alerts work">
              <div class="card border border-base-300 bg-base-100 shadow-sm">
                <div class="card-body p-4">
                  <span class="grid size-9 place-items-center rounded-xl bg-primary/10 text-primary">
                    <AppIcon name="activity" class="size-[18px]" />
                  </span>
                  <h3 class="mt-3 text-sm font-bold tracking-tight">
                    1 · Status changes and incidents
                  </h3>
                  <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                    We check {{ isMonitor ? 'this monitor' : serviceFullName(vendor) }} every
                    {{ pollMinutes }} minutes by default{{ isMonitor ? '' : ', and every 5 minutes while an incident is open' }}.
                    A status change or an incident can trigger an alert, depending on what you pick.
                  </p>
                </div>
              </div>
              <div class="card border border-base-300 bg-base-100 shadow-sm">
                <div class="card-body p-4">
                  <span class="grid size-9 place-items-center rounded-xl bg-primary/10 text-primary">
                    <AppIcon name="bell-ring" class="size-[18px]" />
                  </span>
                  <h3 class="mt-3 text-sm font-bold tracking-tight">2 · One clear message</h3>
                  <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                    The alert names the service, what changed and links to the detail page and
                    incident. No duplicate emails for the same state.
                  </p>
                </div>
              </div>
              <div class="card border border-base-300 bg-base-100 shadow-sm">
                <div class="card-body p-4">
                  <span class="grid size-9 place-items-center rounded-xl bg-primary/10 text-primary">
                    <AppIcon name="shield" class="size-[18px]" />
                  </span>
                  <h3 class="mt-3 text-sm font-bold tracking-tight">3 · You stay in control</h3>
                  <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                    <template v-if="isGuest">
                      Every email carries a one-click unsubscribe link, so stopping the alert takes
                      one click.
                    </template>
                    <template v-else>
                      Every email carries a one-click unsubscribe link. Clear an address or webhook
                      URL to stop that channel for good.
                    </template>
                  </p>
                </div>
              </div>
            </section>
          </div>

          <!-- Sidebar -->
          <aside class="space-y-5 lg:sticky lg:top-24" aria-label="Alert details and service context">
            <div class="card border border-base-300 bg-base-100 shadow-sm">
              <div class="card-body p-5">
                <h2 class="text-sm font-bold tracking-tight">Alert context</h2>
                <div class="mt-3">
                  <div class="glance-row">
                    <span class="text-base-content/45">Service</span>
                    <span class="text-right font-medium">{{ serviceFullName(vendor) }}</span>
                  </div>
                  <div class="glance-row">
                    <span class="text-base-content/45">Current status</span>
                    <StatusBadge :status="vendor.status" />
                  </div>
                  <div class="glance-row">
                    <span class="text-base-content/45">Active incident</span>
                    <span class="text-right font-medium">
                      <template v-if="openIncidents.length">
                        {{ openIncidents.length }} ·
                        {{ incidentStatusLabel(latestOpenIncident?.status) || 'Open' }}
                      </template>
                      <template v-else>None</template>
                    </span>
                  </div>
                  <div class="glance-row">
                    <span class="text-base-content/45">Components</span>
                    <span class="text-right font-medium">
                      <template v-if="componentTotal">
                        {{ operationalCount }} of {{ componentTotal }} operational
                      </template>
                      <template v-else>None reported</template>
                    </span>
                  </div>
                </div>
              </div>
            </div>

            <div class="alerts-card card border border-base-300 shadow-sm">
              <div class="card-body p-5">
                <div class="flex items-center gap-3">
                  <span class="grid size-9 place-items-center rounded-xl bg-primary/10 text-primary">
                    <AppIcon name="info" class="size-[18px]" />
                  </span>
                  <div>
                    <h2 class="text-sm font-bold tracking-tight">Manage or unsubscribe</h2>
                    <p class="mt-0.5 text-xs text-base-content/45">
                      {{
                        isGuest
                          ? 'Your alert is tied to your email address.'
                          : 'Everything here is saved to your account.'
                      }}
                    </p>
                  </div>
                </div>
                <ul class="mt-3 space-y-2.5 text-xs leading-relaxed text-base-content/55">
                  <li class="flex items-start gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>
                      <strong class="font-semibold text-base-content/70">One-click stop:</strong>
                      every email has a link that pauses or ends the alert.
                    </span>
                  </li>
                  <li class="flex items-start gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>
                      <strong class="font-semibold text-base-content/70">Edit anytime:</strong>
                      {{
                        isGuest
                          ? 'come back to this page with the same address to change the alert.'
                          : 'come back to this page to change the address, channels or what you watch.'
                      }}
                    </span>
                  </li>
                  <li class="flex items-start gap-2">
                    <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>
                      <strong class="font-semibold text-base-content/70">Nothing shared:</strong>
                      your address is used only to deliver alerts for this service.
                    </span>
                  </li>
                </ul>
                <NuxtLink
                  v-if="isGuest"
                  :to="signInLink"
                  class="btn btn-outline btn-sm mt-4 w-full gap-1.5 border-base-300 bg-base-100"
                >
                  <AppIcon name="bell" class="size-3.5" />Sign in to manage alerts
                </NuxtLink>
                <NuxtLink
                  v-else
                  to="/alerts"
                  class="btn btn-outline btn-sm mt-4 w-full gap-1.5 border-base-300 bg-base-100"
                >
                  <AppIcon name="bell" class="size-3.5" />Manage your alerts
                </NuxtLink>
              </div>
            </div>

            <div v-if="siblings.length" class="card border border-base-300 bg-base-100 shadow-sm">
              <div class="card-body p-5">
                <h2 class="text-sm font-bold tracking-tight">Alerts for other services</h2>
                <p class="mt-1 text-xs text-base-content/45">
                  Each service has its own alert and its own settings.
                </p>
                <div class="mt-2">
                  <NuxtLink
                    v-for="service in siblings"
                    :key="service.slug"
                    :to="`/alerts/${service.slug}#email`"
                    class="sidebar-link-row"
                  >
                    <span class="min-w-0">
                      <span class="block text-sm font-semibold">{{ serviceDisplayName(service) }}</span>
                      <span
                        v-if="serviceRegionCode(service)"
                        class="mt-0.5 block font-mono text-[10px] text-base-content/35"
                      >
                        {{ serviceRegionCode(service) }}
                      </span>
                    </span>
                    <StatusBadge :status="service.status" size="xs" />
                  </NuxtLink>
                </div>
              </div>
            </div>

            <div
              class="rounded-xl border border-base-300/70 bg-base-100/50 p-4 text-[11px] leading-relaxed text-base-content/45"
            >
              <p class="flex items-start gap-2">
                <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0" />
                <span v-if="isGuest">
                  Want more channels or components? Open
                  <NuxtLink :to="signInLink" class="text-primary hover:underline">Sign in</NuxtLink>
                  and the alert can move to an account.
                </span>
                <span v-else>
                  Your alert settings live on your account. Open
                  <NuxtLink to="/alerts" class="text-primary hover:underline">Your alerts</NuxtLink>
                  to pause, resume or remove them at any time.
                </span>
              </p>
            </div>
          </aside>
        </div>
      </template>

      <p v-else-if="loading" class="mt-6 flex items-center gap-2 text-sm text-base-content/55">
        <span class="loading loading-spinner loading-xs" />Loading…
      </p>
    </div>

    <WebhookSecretDialog
      v-if="secretOpen"
      :secret="secretValue"
      :busy="secretBusy"
      :error="secretError"
      :rotating="secretRotating"
      @generate="generateSecret"
      @close="closeSecret"
    />
  </div>
  </ClientOnly>
</template>
