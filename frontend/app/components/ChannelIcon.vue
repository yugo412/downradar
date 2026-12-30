<script setup lang="ts">
// The local brand mark of one alert channel. The SVGs live in public/channels
// and are used as masks, so a mark takes the current text colour in either
// theme instead of carrying a fixed fill.
type Channel = 'email' | 'webhook' | 'telegram' | 'slack' | 'discord' | 'teams' | 'lark' | 'ntfy' | 'push' | 'rss'

const props = defineProps<{ kind: Channel }>()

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

const logoUrl = computed(() => `url(${LOGOS[props.kind]})`)
</script>

<template>
  <span
    class="channel-icon"
    :style="{ '--channel-logo': logoUrl }"
    aria-hidden="true"
  />
</template>
