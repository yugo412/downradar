<script setup lang="ts">
import type { ComponentHistory, ComponentHistoryDay, ComponentStatus } from '~/types/api'

const props = defineProps<{
  component: ComponentStatus
  history: ComponentHistory | null
  busy: boolean
  error: string
  endLabel: string
  canManage: boolean
  hideBusy: boolean
}>()

const emit = defineEmits<{ 'toggle-hidden': [hidden: boolean] }>()

const HISTORY_BAR_CLASS: Record<string, string> = {
  ok: 'u-ok',
  maintenance: 'u-maint',
  degraded: 'u-warn',
  partial: 'u-warn',
  major: 'u-bad',
  unknown: 'u-none',
  '': 'u-none',
}

function historyBarClass(status: string): string {
  return HISTORY_BAR_CLASS[status] ?? 'u-none'
}

function dayLabel(day: string): string {
  const parsed = new Date(`${day}T00:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return day
  return parsed.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
}

function dayTooltip(day: ComponentHistoryDay): string {
  return `${dayLabel(day.date)} · ${day.status ? statusMeta(day.status).label : 'No data'}`
}

function historyAria(): string {
  const days = props.history?.days ?? []
  if (!days.length) return `Status history of ${props.component.name}`
  const first = days[0]!.date
  const last = days[days.length - 1]!.date
  return `Status history of ${props.component.name} from ${dayLabel(first)} to ${dayLabel(last)}`
}

const empty = computed(() => !props.history?.days.some((day) => day.status))
</script>

<template>
  <div class="rounded-xl border border-base-300 bg-base-100 p-4">
    <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
      <div class="flex flex-wrap items-center gap-2">
        <span class="font-medium">{{ component.name }}</span>
        <span :class="statusMeta(component.status).ink">
          {{ statusMeta(component.status).label }}
        </span>
      </div>
      <button
        v-if="canManage"
        type="button"
        class="btn btn-outline btn-xs h-8 border-base-300 bg-base-100"
        :disabled="hideBusy"
        @click="emit('toggle-hidden', !component.hidden)"
      >
        <span v-if="hideBusy" class="loading loading-spinner loading-xs" />
        {{ component.hidden ? 'Show on the page' : 'Hide from the page' }}
      </button>
    </div>

    <div v-if="busy" class="flex justify-center py-6">
      <span class="loading loading-spinner loading-sm" />
    </div>
    <p v-else-if="error" role="alert" class="py-4 text-sm text-error">{{ error }}</p>
    <template v-else-if="history">
      <div class="uptime-bar mt-3" role="img" :aria-label="historyAria()">
        <span
          v-for="day in history.days"
          :key="day.date"
          :class="historyBarClass(day.status)"
          :title="dayTooltip(day)"
        />
      </div>
      <div class="mt-2 flex items-center justify-between text-xs text-base-content/45">
        <span>{{ dayLabel(history.days[0]?.date ?? '') }}</span>
        <span>{{ endLabel }}</span>
      </div>
      <p v-if="empty" class="mt-2 text-xs text-base-content/45">
        No status has been recorded for this component in this period.
      </p>
    </template>
    <div v-else class="flex justify-center py-6">
      <span class="loading loading-spinner loading-sm" />
    </div>
  </div>
</template>
