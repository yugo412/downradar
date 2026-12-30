<script setup lang="ts">
// One channel in the alert builder's left column. The row selects the channel
// and the switch on the right turns it on or off. Pausing is a real request on
// its own, so the switch stays disabled until the channel has something saved
// to pause.
type Channel = 'email' | 'webhook' | 'telegram' | 'slack' | 'discord' | 'teams' | 'lark' | 'ntfy' | 'push' | 'rss'

const props = defineProps<{
  label: string
  icon: Channel
  active: boolean
  on: boolean
  paused?: boolean
  busy?: boolean
  disabled?: boolean
}>()

const emit = defineEmits<{
  select: []
  pause: [event: Event]
}>()

const LOGOS: Record<Channel, string> = {
  email: '/channels/email.svg',
  webhook: '/channels/webhook.svg',
  telegram: '/channels/telegram.svg',
  slack: '/channels/slack.svg',
  discord: '/channels/discord.svg',
  teams: '/channels/teams.svg',
  lark: '/channels/lark.svg',
  ntfy: '/channels/ntfy.svg',
  push: '/channels/push.svg',
  rss: '/channels/rss.svg',
}

const logoUrl = computed(() => `url(${LOGOS[props.icon]})`)
const switchTitle = computed(() => {
  if (!props.on) return `Set up ${props.label} first to turn it on`
  return props.paused ? `Enable ${props.label} alerts` : `Pause ${props.label} alerts`
})
</script>

<template>
  <div
    class="alert-way"
    :class="{ 'is-active': active, 'is-on': on, 'is-disabled': disabled }"
    :title="disabled ? `Sign in to use ${label}` : undefined"
    @click="emit('select')"
  >
    <button
      type="button"
      class="alert-way-main"
      :id="`tab-${icon}`"
      role="tab"
      :aria-selected="active"
      :aria-controls="icon"
      :aria-disabled="disabled || undefined"
      @click.stop="emit('select')"
    >
      <span
        class="alert-way-logo"
        :style="{ '--channel-logo': logoUrl }"
        aria-hidden="true"
      />
      <span class="min-w-0 flex-1 text-left">{{ label }}</span>
    </button>
    <label
      class="alert-way-switch"
      :class="on ? 'cursor-pointer' : 'cursor-not-allowed'"
      :title="switchTitle"
      @click.stop
    >
      <input
        type="checkbox"
        class="alert-way-checkbox"
        :checked="on && !paused"
        :disabled="!on || busy || disabled"
        :aria-label="`Enable ${label} alerts`"
        :aria-disabled="!on || busy || disabled || undefined"
        @click.stop
        @change="emit('pause', $event)"
      >
      <span class="alert-way-toggle" aria-hidden="true">
        <span class="alert-way-toggle-thumb" />
      </span>
    </label>
  </div>
</template>
