<script setup lang="ts">
import type { PushDevice, PushDeviceList } from '~/types/api'
import type { BrowserPushSubscription } from '~/utils/push'

// The push toggle is the single control for this browser: turning it on asks
// for notification permission and subscribes in that same click, then attaches
// the device to the account or to the guest alert (or holds it until Save when
// the guest alert has no channel yet). A signed-in account's devices are shared
// by its alerts; a guest's devices belong to that guest alert's push channel.
const props = defineProps<{
  enabled: boolean
  publicKey: string
  slug?: string
  guest?: boolean
  token?: string
  push: boolean
  disabled?: boolean
}>()

const emit = defineEmits<{
  'update:push': [value: boolean]
  subscription: [payload: BrowserPushSubscription | null]
  cleared: []
}>()

const supported = ref(false)
const permission = ref<'default' | 'granted' | 'denied' | 'unsupported'>('default')
const iosNeedsInstall = ref(false)
const devices = ref<PushDevice[]>([])
const maxDevices = ref(10)
const loading = ref(true)
const busy = ref(false)
const removing = ref<number | null>(null)
const currentSubscribed = ref(false)
const browserSubscription = ref<BrowserPushSubscription | null>(null)
const error = ref('')
const notice = ref('')

const testing = ref(false)
const testAnswer = ref<{ ok: boolean; devices?: number; error?: string } | null>(null)

const isGuest = computed(() => props.guest === true)
const guestToken = computed(() => String(props.token ?? ''))
const canListDevices = computed(() => !isGuest.value || guestToken.value !== '')
const effectiveEnabled = computed(() => Boolean(props.push) || browserSubscription.value !== null)
const pendingGuest = computed(
  () => isGuest.value && !guestToken.value && browserSubscription.value !== null,
)
const canUsePush = computed(() => supported.value && (props.enabled || effectiveEnabled.value) && !props.disabled)
defineExpose({ requestEnable, turnOff })
const deviceCount = computed(() => devices.value.length + (pendingGuest.value ? 1 : 0))

onMounted(async () => {
  if (typeof window === 'undefined') return
  supported.value = pushSupported()
  permission.value = supported.value ? Notification.permission : 'unsupported'

  const ua = navigator.userAgent
  const ios =
    /iPad|iPhone|iPod/.test(ua) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  const standalone =
    window.matchMedia('(display-mode: standalone)').matches ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true
  iosNeedsInstall.value = ios && !standalone

  await refresh()
  const existing = await getCurrentPushSubscription()
  browserSubscription.value = existing
  if (isGuest.value) {
    currentSubscribed.value = Boolean(
      existing && guestToken.value && props.push && devices.value.length > 0,
    )
    if (existing && pendingGuest.value) emit('subscription', existing)
  } else {
    currentSubscribed.value = Boolean(existing)
  }
})

watch(
  () => guestToken.value,
  (token, before) => {
    if (token && token !== before) {
      notice.value = 'Notifications are on for this device.'
    }
    void refresh()
  },
)

function devicesURL() {
  if (isGuest.value) {
    return `/api/v1/push/guest/${encodeURIComponent(guestToken.value)}/devices`
  }
  return '/api/v1/push/devices'
}

async function refresh() {
  loading.value = true
  error.value = ''
  try {
    if (canListDevices.value) {
      const res = await $fetch<PushDeviceList>(devicesURL())
      devices.value = res.devices ?? []
      maxDevices.value = res.maxDevices ?? (isGuest.value ? 5 : 10)
    } else {
      devices.value = []
      maxDevices.value = 5
    }
  } catch (err) {
    error.value = apiError(err, 'Could not load your push devices.')
  } finally {
    loading.value = false
  }
}

async function refreshDevices() {
  if (!canListDevices.value) {
    devices.value = []
    return
  }
  const res = await $fetch<PushDeviceList>(devicesURL())
  devices.value = res.devices ?? []
  maxDevices.value = res.maxDevices ?? (isGuest.value ? 5 : 10)
}

function deviceName(device: PushDevice) {
  return device.label || device.userAgent.slice(0, 70) || 'Push device'
}

function browserDeviceName() {
  return browserSubscription.value?.label || pushDeviceLabel() || 'This browser'
}

// The toggle's change event is the user gesture: ask for permission, subscribe
// the browser and attach the device right here rather than through a separate
// enable button.
async function onToggle(event: Event) {
  const box = event.target as HTMLInputElement
  const want = box.checked
  if (!want) {
    await turnOff()
    return
  }
  if (!canUsePush.value || busy.value) {
    box.checked = false
    error.value = !supported.value
      ? 'This browser does not support Web Push notifications, or the page is not on a secure connection.'
      : 'Web Push is not available right now.'
    return
  }
  const ok = await requestEnable()
  if (!ok) {
    box.checked = false
    return
  }
  emit('update:push', true)
}

// The sidebar switch uses the same permission + subscribe flow as the panel's
// switch. The caller decides what the enabled state means once this succeeds.
async function requestEnable(): Promise<boolean> {
  if (currentSubscribed.value && browserSubscription.value) return true
  if (busy.value) return false
  if (!canUsePush.value) {
    if (!supported.value) {
      error.value = 'This browser does not support Web Push notifications, or the page is not on a secure connection.'
    } else if (!props.enabled && !effectiveEnabled.value) {
      error.value = 'Web Push is not available right now.'
    }
    return false
  }

  busy.value = true
  error.value = ''
  notice.value = ''
  testAnswer.value = null
  try {
    const result = await subscribePushDevice(props.publicKey)
    if (!result.ok || !result.subscription) {
      permission.value = result.permission ?? permission.value
      error.value = result.error ?? 'Could not turn on notifications on this browser.'
      return false
    }
    permission.value = result.permission ?? 'granted'
    browserSubscription.value = result.subscription
    currentSubscribed.value = true

    if (isGuest.value) {
      if (guestToken.value) {
        await $fetch(devicesURL(), { method: 'POST', body: result.subscription })
        await refreshDevices()
      }
      emit('subscription', result.subscription)
      return true
    }
    await $fetch('/api/v1/push/devices', { method: 'POST', body: result.subscription })
    await refreshDevices()
    return true
  } catch (err) {
    error.value = apiError(err, 'Could not turn on notifications on this browser.')
    return false
  } finally {
    busy.value = false
  }
}

// Turning the toggle off stops this alert's push. For a guest, the browser
// subscription and server device are removed too because the guest has no
// account to manage them elsewhere; a signed-in account keeps the browser
// device for its other alerts and can remove it from the list.
async function turnOff() {
  error.value = ''
  notice.value = ''
  testAnswer.value = null
  emit('update:push', false)

  if (isGuest.value && !guestToken.value) {
    // The alert has not been saved yet, so there is no server channel to pause;
    // unsubscribe this browser so the pending device disappears with the switch.
    busy.value = true
    try {
      const registration = await navigator.serviceWorker.getRegistration('/')
      const subscription = registration ? await registration.pushManager.getSubscription() : null
      if (subscription) await subscription.unsubscribe()
      browserSubscription.value = null
      currentSubscribed.value = false
      emit('subscription', null)
      notice.value = 'Notifications are off for this browser.'
    } catch (err) {
      error.value = apiError(err, 'Could not turn off notifications on this browser.')
    } finally {
      busy.value = false
    }
    return
  }

  // The caller pauses the saved channel; the browser subscription stays so the
  // switch can turn it back on without asking for permission again.
  notice.value = 'Push notifications are off for this alert.'
}

// Used by the device list's "turn off on this device" control on a signed-in
// account, where the alert toggle and the browser device are separate ideas.
async function disableCurrentDevice() {
  if (busy.value) return
  error.value = ''
  notice.value = ''
  busy.value = true
  try {
    const registration = await navigator.serviceWorker.getRegistration('/')
    const subscription = registration ? await registration.pushManager.getSubscription() : null
    const endpoint = subscription?.endpoint ?? browserSubscription.value?.endpoint ?? ''
    if (subscription) await subscription.unsubscribe()
    browserSubscription.value = null
    currentSubscribed.value = false
    if (endpoint) {
      await $fetch('/api/v1/push/devices', { method: 'DELETE', body: { endpoint } }).catch(() => {})
    }
    await refreshDevices()
    notice.value = 'Notifications are off for this device.'
  } catch (err) {
    error.value = apiError(err, 'Could not turn off notifications on this browser.')
  } finally {
    busy.value = false
  }
}

async function removeDevice(device: PushDevice) {
  removing.value = device.id
  error.value = ''
  notice.value = ''
  try {
    const url = isGuest.value
      ? `${devicesURL()}/${device.id}`
      : `/api/v1/push/devices/${device.id}`
    const wasLastGuest = isGuest.value && devices.value.length <= 1
    await $fetch(url, { method: 'DELETE' })
    if (wasLastGuest) {
      const registration = await navigator.serviceWorker.getRegistration('/')
      const subscription = registration ? await registration.pushManager.getSubscription() : null
      if (subscription) await subscription.unsubscribe()
      devices.value = []
      browserSubscription.value = null
      currentSubscribed.value = false
      emit('subscription', null)
      emit('cleared')
    } else {
      await refreshDevices()
    }
    notice.value = `Removed ${deviceName(device)}.`
  } catch (err) {
    error.value = apiError(err, 'Could not remove that push device.')
  } finally {
    removing.value = null
  }
}

async function sendTest() {
  if (!props.slug || testing.value) return
  testing.value = true
  testAnswer.value = null
  error.value = ''
  try {
    if (isGuest.value) {
      testAnswer.value = await $fetch<{ ok: boolean; devices?: number; error?: string }>(
        `/api/v1/push/guest/${encodeURIComponent(guestToken.value)}/test`,
        { method: 'POST', body: {} },
      )
    } else {
      testAnswer.value = await $fetch<{ ok: boolean; devices?: number; error?: string }>(
        `/api/v1/vendors/${encodeURIComponent(props.slug)}/alerts/push/test`,
        { method: 'POST', body: {} },
      )
    }
  } catch (err) {
    testAnswer.value = {
      ok: false,
      error: apiError(err, 'The test notification could not be sent.'),
    }
  } finally {
    testing.value = false
  }
}
</script>

<template>
  <div class="mt-4 space-y-4">
    <AlertBox
      v-if="!enabled"
      tone="warning"
      title="Web Push is not available right now"
    >
      The site has no VAPID keys configured. Push notifications use the same
      alert delivery loop as email, so they stay off until both keys are set.
    </AlertBox>

    <template v-else>
      <div class="rounded-xl border border-base-300/80 bg-base-200/35 p-4">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0">
            <p class="flex flex-wrap items-center gap-2 text-sm font-semibold">
              This device
              <span
                class="badge badge-soft badge-sm"
                :class="currentSubscribed && push ? 'badge-success' : 'badge-secondary'"
              >
                {{ currentSubscribed && push ? 'Notifications on' : 'Notifications off' }}
              </span>
            </p>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              <template v-if="isGuest">
                A guest push alert watches the whole service and needs no account. The switch below
                asks your browser for permission and turns push on in one step.
              </template>
              <template v-else>
                Turning the switch on asks your browser for permission and registers it to your
                account. Your other devices stay subscribed when you turn this one off.
              </template>
            </p>
          </div>
          <div v-if="currentSubscribed && push && !isGuest" class="flex shrink-0 flex-wrap gap-2">
            <button
              type="button"
              class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
              :disabled="busy"
              @click="disableCurrentDevice"
            >
              <span v-if="busy" class="loading loading-spinner loading-xs" />
              Turn off notifications on this device
            </button>
          </div>
        </div>

        <label
          class="mt-3 flex cursor-pointer items-start gap-3 rounded-xl border border-base-300/80 bg-base-100/70 p-3"
        >
          <input
            type="checkbox"
            class="switch switch-sm switch-primary mt-0.5"
            :checked="push"
            :disabled="busy || !supported || (!enabled && !effectiveEnabled) || disabled"
            @change="onToggle"
          >
          <span class="min-w-0">
            <span class="block text-sm font-medium">
              {{ isGuest ? 'Send this alert to this browser' : 'Send this alert to my push devices' }}
            </span>
            <span class="mt-1 block text-xs leading-relaxed text-base-content/50">
              <template v-if="isGuest">
                Clicking this switch asks for notification permission and subscribes this browser to
                the whole service. Sign in if you want to pick individual components for push.
              </template>
              <template v-else>
                Clicking this switch asks for notification permission and registers this browser,
                then sends this alert to every device on your account.
              </template>
            </span>
          </span>
        </label>

        <p v-if="!supported" class="mt-3 text-xs text-error">
          This browser does not support Web Push notifications, or the page is not on a secure
          connection. Use a browser with Push API support.
        </p>
        <p v-else-if="permission === 'denied'" class="mt-3 text-xs text-error">
          Notifications are blocked for this site in your browser. Allow notifications for this
          site in the browser settings, reload the page, then turn the switch on again.
        </p>
        <p v-else-if="permission === 'default'" class="mt-3 text-xs leading-relaxed text-base-content/50">
          Your browser will ask for notification permission when you turn the switch on.
        </p>
        <p v-if="iosNeedsInstall" class="mt-3 text-xs leading-relaxed text-base-content/55">
          On iPhone and iPad, Web Push works only after adding DownRadar to the Home Screen from
          Safari (Share → Add to Home Screen) and opening it from there.
        </p>

        <p v-if="error" class="mt-3 text-xs text-error">{{ error }}</p>
        <p v-if="notice" class="mt-3 text-xs text-success">{{ notice }}</p>
      </div>

      <div>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h4 class="text-sm font-semibold">Your devices</h4>
          <span class="text-[11px] text-base-content/45">
            {{ deviceCount }} of {{ maxDevices }} devices
          </span>
        </div>

        <p v-if="loading" class="mt-2 text-xs text-base-content/50">Loading devices…</p>
        <p v-else-if="!deviceCount" class="mt-2 text-xs text-base-content/50">
          No push devices yet. Turn the switch on above to add this browser.
        </p>
        <ul v-else class="mt-2 divide-y divide-base-300/60 rounded-xl border border-base-300/80">
          <li
            v-if="pendingGuest"
            class="flex flex-wrap items-start justify-between gap-3 p-3"
          >
            <div class="min-w-0">
              <p class="text-sm font-medium">{{ browserDeviceName() }}</p>
              <p class="mt-0.5 text-[11px] text-base-content/45">
                Notifications are on for this browser.
              </p>
            </div>
            <button
              type="button"
              class="btn btn-text btn-xs h-7 shrink-0 px-2 text-[11px] font-semibold text-error"
              :disabled="busy"
              @click="turnOff"
            >
              Remove
            </button>
          </li>
          <li
            v-for="device in devices"
            :key="device.id"
            class="flex flex-wrap items-start justify-between gap-3 p-3"
          >
            <div class="min-w-0">
              <p class="text-sm font-medium">{{ deviceName(device) }}</p>
              <p class="mt-0.5 text-[11px] text-base-content/45">
                Added <LiveAgo :at="device.createdAt" />
                <template v-if="device.lastUsedAt">
                  · last delivered <LiveAgo :at="device.lastUsedAt" />
                </template>
              </p>
              <p v-if="device.error" class="mt-1 text-[11px] break-words text-error">
                Last error <LiveAgo :at="device.lastFailureAt" />: {{ device.error }}
              </p>
            </div>
            <button
              type="button"
              class="btn btn-text btn-xs h-7 shrink-0 px-2 text-[11px] font-semibold text-error"
              :disabled="removing === device.id"
              @click="removeDevice(device)"
            >
              <span v-if="removing === device.id" class="loading loading-spinner loading-xs" />
              Remove
            </button>
          </li>
        </ul>
      </div>

      <div v-if="(!isGuest || guestToken) && devices.length" class="flex flex-wrap items-center gap-3">
        <button
          type="button"
          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
          :disabled="testing"
          @click="sendTest"
        >
          <span v-if="testing" class="loading loading-spinner loading-xs" />
          Send a test notification
        </button>
        <span class="text-xs text-base-content/45">
          A test notification goes to these registered push devices now.
        </span>
      </div>

      <div
        v-if="testAnswer"
        class="rounded-xl border border-base-300/80 bg-base-200/50 p-3"
      >
        <p class="flex flex-wrap items-center gap-2 text-sm">
          <span class="font-medium">Test notification</span>
          <span
            class="badge badge-soft badge-sm"
            :class="testAnswer.ok ? 'badge-success' : 'badge-error'"
          >
            {{ testAnswer.ok ? 'sent' : 'failed' }}
          </span>
        </p>
        <p v-if="testAnswer.error" class="mt-2 text-xs break-words text-error">
          {{ errorSentence(testAnswer.error) }}
        </p>
        <p v-else class="mt-1 text-xs text-base-content/55">
          Sent to {{ testAnswer.devices ?? 1 }} device{{ (testAnswer.devices ?? 1) === 1 ? '' : 's' }}.
        </p>
      </div>
    </template>
  </div>
</template>
