<script setup lang="ts">
import type { ComponentStatus, StatusHistoryDay } from '~/types/api'

const props = defineProps<{
  component: ComponentStatus
  historyDays: StatusHistoryDay[]
  historyLoading: boolean
  historyOpen: boolean
  canManageServices: boolean
  isOwner: boolean
  hideBusy: boolean
}>()

const emit = defineEmits<{
  toggleHistory: [sourceId: string]
  setHidden: [component: ComponentStatus, hidden: boolean]
}>()

function statusDot(status: string): string {
  switch (status) {
    case 'ok':
      return 'bg-success'
    case 'maintenance':
      return 'bg-info'
    case 'degraded':
    case 'partial':
      return 'bg-warning'
    case 'major':
      return 'bg-error'
    default:
      return 'bg-base-content/30'
  }
}

function isIssue(component: ComponentStatus): boolean {
  return component.status !== 'ok' && component.status !== 'maintenance'
}

function historyDomId(sourceId: string): string {
  return `component-history-${sourceId.replace(/[^a-zA-Z0-9_-]+/g, '-')}`
}
</script>

<template>
  <tr class="component-row">
    <td>
      <div class="component-name-cell">
        <span class="component-dot-slot">
          <span
            class="component-status-dot rounded-full"
            :class="[statusDot(component.status), isIssue(component) ? 'size-2' : 'size-1.5']"
          />
        </span>
        <div class="min-w-0 flex-1">
          <p class="font-medium text-base-content">
            <button
              type="button"
              class="component-name-toggle inline-flex items-start text-left md:hidden"
              :aria-expanded="historyOpen"
              :aria-controls="`${historyDomId(component.sourceId)} ${historyDomId(component.sourceId)}-wide`"
              @click="emit('toggleHistory', component.sourceId)"
            >
              <AppIcon
                name="chevron-right"
                class="component-history-chevron size-3.5 shrink-0 text-base-content/35 transition-transform"
                :class="historyOpen ? 'rotate-90' : ''"
              />
              <span>{{ component.name }}</span>
            </button>
            <span class="hidden md:inline">{{ component.name }}</span>
            <span v-if="component.hidden" class="badge badge-soft badge-secondary badge-xs ml-1">
              Hidden
            </span>
            <ClientOnly>
              <button
                v-if="canManageServices"
                type="button"
                class="ml-1.5 align-middle text-[11px] font-medium text-base-content/35 hover:text-primary"
                :disabled="hideBusy"
                :aria-label="
                  component.hidden
                    ? `Show ${component.name} on the page`
                    : `Hide ${component.name} from the page`
                "
                @click="emit('setHidden', component, !component.hidden)"
              >
                <span v-if="hideBusy" class="loading loading-spinner loading-xs" />
                {{ component.hidden ? 'Show' : 'Hide' }}
              </button>
            </ClientOnly>
          </p>
          <ClientOnly>
            <div
              v-if="component.url && isOwner"
              class="mt-0.5 font-mono text-[11px] break-all text-base-content/45"
            >
              {{ component.url }}
              <span class="badge badge-soft badge-secondary badge-xs">
                Visible only to you
              </span>
            </div>
          </ClientOnly>
        </div>
      </div>
    </td>
    <td class="align-top">
      <StatusBadge :status="component.status" size="sm" />
    </td>
    <td class="hidden text-xs whitespace-nowrap text-base-content/45 sm:table-cell">
      <LiveAgo v-if="component.changedAt" :at="component.changedAt" />
      <span v-else class="text-base-content/35">none</span>
    </td>
    <td class="hidden md:table-cell">
      <div class="uptime-cell">
        <StatusHistoryStrip
          :days="historyDays"
          :name="component.name"
          :loading="historyLoading"
        />
      </div>
    </td>
  </tr>
  <tr
    v-if="historyOpen"
    :id="historyDomId(component.sourceId)"
    class="history-row sm:hidden"
  >
    <td colspan="2">
      <p class="text-[10px] font-bold uppercase tracking-[0.08em] text-base-content/40">
        60-day history · UTC
      </p>
      <div class="mt-1">
        <StatusHistoryStrip
          :days="historyDays"
          :name="component.name"
          :loading="historyLoading"
        />
      </div>
      <p class="mt-1 text-[10px] text-base-content/40">
        Swipe sideways to see all 60 days.
      </p>
    </td>
  </tr>
  <tr
    v-if="historyOpen"
    :id="`${historyDomId(component.sourceId)}-wide`"
    class="history-row hidden sm:table-row md:hidden"
  >
    <td colspan="3">
      <p class="text-[10px] font-bold uppercase tracking-[0.08em] text-base-content/40">
        60-day history · UTC
      </p>
      <div class="mt-1">
        <StatusHistoryStrip
          :days="historyDays"
          :name="component.name"
          :loading="historyLoading"
        />
      </div>
      <p class="mt-1 text-[10px] text-base-content/40">
        Swipe sideways to see all 60 days.
      </p>
    </td>
  </tr>
</template>
