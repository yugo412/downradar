<script setup lang="ts">
import type { StatusHistoryDay, StatusHistorySeries } from '~/types/api'

const props = withDefaults(
  defineProps<{
    series: StatusHistorySeries | null
    today: string
    loading?: boolean
    error?: string
    days?: number
  }>(),
  { loading: false, error: '', days: 30 },
)

const emit = defineEmits<{ retry: [] }>()

const activeIndex = ref<number | null>(null)
const pinned = ref(false)
const barsRef = ref<HTMLElement | null>(null)

const allDays = computed<StatusHistoryDay[]>(() => props.series?.days ?? [])
const visibleDays = computed(() => allDays.value.slice(-props.days))

const trackedDayCount = computed(
  () =>
    visibleDays.value.filter(
      (day) => day.trackedSeconds > 0 || (day.approximate && Boolean(day.worst)),
    ).length,
)

const hasData = computed(() => visibleDays.value.length > 0 && trackedDayCount.value > 0)

const todayDay = computed(() => {
  if (!props.today) return null
  return visibleDays.value.find((day) => day.date === props.today) ?? null
})

const summaryLine = computed(() => {
  const total = visibleDays.value.length || props.days
  const parts = [`${total} days`, `${trackedDayCount.value} tracked`]
  if (todayDay.value && todayDay.value.trackedSeconds > 0 && !todayDay.value.complete) {
    parts.push(`Today ${formatSpanSeconds(todayDay.value.trackedSeconds)} tracked`)
  }
  parts.push('Based on DownRadar checks')
  return parts.join(' · ')
})

const chartAria = computed(() => {
  if (!visibleDays.value.length) return 'Status history: no history recorded yet'
  const first = visibleDays.value[0]!.date
  const last = visibleDays.value[visibleDays.value.length - 1]!.date
  return `Component-weighted observed status history from ${dayFullDateUTC(first)} to ${dayFullDateUTC(last)} in UTC, ${trackedDayCount.value} of ${visibleDays.value.length} days tracked. ${summaryLine.value}`
})

const activeDay = computed(() =>
  activeIndex.value == null ? null : (visibleDays.value[activeIndex.value] ?? null),
)

const tooltipLeft = computed(() => {
  if (activeIndex.value == null) return '50%'
  const count = Math.max(1, visibleDays.value.length)
  const percent = ((activeIndex.value + 0.5) / count) * 100
  return `${Math.min(80, Math.max(20, percent))}%`
})

const firstDateLabel = computed(() => {
  const first = visibleDays.value[0]
  return first ? dayShortDateUTC(first.date) : ''
})
const lastDateLabel = computed(() => {
  const last = visibleDays.value[visibleDays.value.length - 1]
  if (!last) return ''
  return props.today && last.date === props.today ? 'Today' : dayShortDateUTC(last.date)
})

const legend = [
  { status: 'ok', label: 'Operational' },
  { status: 'degraded', label: 'Degraded' },
  { status: 'partial', label: 'Partial outage' },
  { status: 'major', label: 'Major outage' },
  { status: 'maintenance', label: 'Maintenance' },
  { status: 'unknown', label: 'Unknown' },
  { status: 'none', label: 'No data / untracked' },
]

const skeletonDays = computed(() => Array.from({ length: Math.min(props.days, 30) }))

function showDay(index: number) {
  activeIndex.value = index
}

function hoverDay(index: number) {
  if (!pinned.value) activeIndex.value = index
}

function leaveChart() {
  if (!pinned.value) activeIndex.value = null
}

function toggleDay(index: number) {
  if (pinned.value && activeIndex.value === index) {
    pinned.value = false
    activeIndex.value = null
    return
  }
  pinned.value = true
  activeIndex.value = index
}

function focusDay(index: number) {
  activeIndex.value = index
}

function blurDay() {
  if (!pinned.value) activeIndex.value = null
}

function onKeydown(event: KeyboardEvent, index: number) {
  const count = visibleDays.value.length
  if (!count) return
  let next = -1
  if (event.key === 'ArrowRight') next = Math.min(count - 1, index + 1)
  else if (event.key === 'ArrowLeft') next = Math.max(0, index - 1)
  else if (event.key === 'Home') next = 0
  else if (event.key === 'End') next = count - 1
  else if (event.key === 'Escape') {
    pinned.value = false
    activeIndex.value = null
    return
  } else if (event.key === 'Enter' || event.key === ' ') {
    // Let the button click toggle the pinned popover.
    return
  }
  if (next < 0) return
  event.preventDefault()
  activeIndex.value = next
  const buttons = barsRef.value?.querySelectorAll<HTMLButtonElement>('.status-history-day')
  buttons?.[next]?.focus()
}

function statusRows(day: StatusHistoryDay) {
  return dayStatusLines(day)
}

function componentCountsText(day: StatusHistoryDay) {
  return dayComponentCountsText(day)
}

function daySecondsCell(day: StatusHistoryDay, status: keyof StatusHistoryDay['seconds']) {
  const seconds = day.seconds?.[status] ?? 0
  return seconds > 0 ? formatSpanSeconds(seconds) : '—'
}
</script>

<template>
  <section
    class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm sm:p-5"
    aria-labelledby="status-history-title"
  >
    <div class="flex flex-wrap items-start justify-between gap-x-4 gap-y-1">
      <div>
        <h2 id="status-history-title" class="text-sm font-bold tracking-tight">
          Status history
        </h2>
        <p class="mt-0.5 text-xs text-base-content/45">
          Last {{ visibleDays.length || days }} days · UTC
        </p>
      </div>
      <span class="text-[11px] font-medium text-base-content/40">Days in UTC</span>
    </div>
    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
      {{ summaryLine }}
    </p>
    <p class="mt-0.5 text-[11px] leading-relaxed text-base-content/45">
      Service bars are component-weighted: each active component counts equally.
    </p>

    <div
      class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-[11px] text-base-content/60"
      aria-label="Status history legend"
    >
      <span v-for="item in legend" :key="item.status" class="inline-flex items-center gap-1.5">
        <span class="status-history-swatch" :class="statusHistoryClass(item.status)" />
        {{ item.label }}
      </span>
    </div>

    <div v-if="loading" class="status-history-bars mt-4" aria-busy="true" aria-label="Loading status history">
      <span
        v-for="index in skeletonDays"
        :key="`history-skeleton-${index}`"
        class="status-history-skeleton animate-pulse motion-reduce:animate-none"
      />
    </div>
    <div
      v-else-if="error"
      class="mt-4 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-base-300/70 bg-base-200/40 px-3 py-2.5 text-xs text-base-content/55"
    >
      <span>{{ error }}</span>
      <button type="button" class="link link-hover link-primary font-semibold" @click="emit('retry')">
        Try again
      </button>
    </div>
    <div
      v-else-if="!hasData"
      class="empty-state mt-4 rounded-xl px-4 py-6 text-center text-sm text-base-content/50"
    >
      No history recorded yet.
    </div>
    <template v-else>
      <div class="status-history-chart relative mt-4" @mouseleave="leaveChart">
        <div
          ref="barsRef"
          class="status-history-bars"
          role="group"
          :aria-label="chartAria"
        >
          <button
            v-for="(day, index) in visibleDays"
            :key="day.date"
            type="button"
            class="status-history-day"
            :class="{ 'is-active': activeIndex === index }"
            :aria-label="dayAriaLabel(day, today)"
            :aria-describedby="activeIndex === index ? 'status-history-tip' : undefined"
            @mouseenter="hoverDay(index)"
            @focus="focusDay(index)"
            @blur="blurDay"
            @click="toggleDay(index)"
            @keydown="onKeydown($event, index)"
          >
            <span class="status-history-track">
              <span
                v-for="segment in daySegments(day)"
                :key="`${segment.status}-${segment.approximate ? 'approx' : 'tracked'}`"
                class="status-history-seg"
                :class="[
                  statusHistoryClass(segment.status),
                  { 'is-approx': segment.approximate },
                ]"
                :style="{ height: `${segment.percent}%` }"
              />
            </span>
          </button>
        </div>

        <div
          v-if="activeDay"
          id="status-history-tip"
          role="tooltip"
          class="status-history-tooltip"
          :style="{ left: tooltipLeft }"
        >
          <p class="text-xs font-semibold text-base-content">
            {{ dayHeadingUTC(activeDay, today) }}
          </p>
          <ul v-if="statusRows(activeDay).length && !(activeDay.approximate && activeDay.trackedSeconds === 0)" class="mt-1.5 space-y-1">
            <li
              v-for="line in statusRows(activeDay)"
              :key="line.status"
              class="flex items-center gap-1.5 text-[11px] text-base-content/70"
            >
              <span class="status-history-swatch" :class="statusHistoryClass(line.status)" />
              <span>{{ formatSpanSeconds(line.seconds) }} {{ statusMeta(line.status).label.toLowerCase() }}</span>
            </li>
          </ul>
          <p
            v-else-if="activeDay.approximate && activeDay.trackedSeconds === 0 && activeDay.worst"
            class="mt-1.5 flex items-center gap-1.5 text-[11px] text-base-content/70"
          >
            <span class="status-history-swatch" :class="statusHistoryClass(activeDay.worst)" />
            <span>{{ statusMeta(activeDay.worst).label }} · By day worst state (approximate)</span>
          </p>
          <p v-else class="mt-1.5 text-[11px] text-base-content/55">No data tracked</p>
          <p class="mt-1.5 text-[11px] text-base-content/55">
            Tracked {{ formatSpanSeconds(activeDay.trackedSeconds) }} of 24h
            <template v-if="!activeDay.complete"> · so far today</template>
          </p>
          <p
            v-if="activeDay.componentWeighted && componentCountsText(activeDay)"
            class="mt-1 text-[11px] text-base-content/60"
          >
            Components: {{ componentCountsText(activeDay) }}
          </p>
          <p v-if="activeDay.worst" class="mt-1 text-[11px] text-base-content/60">
            Worst: {{ statusMeta(activeDay.worst).label }}
          </p>
          <p v-if="activeDay.approximate" class="mt-0.5 text-[10px] text-base-content/45">
            By day worst state · approximate until rollups fill in
          </p>
        </div>
      </div>

      <div class="mt-1.5 flex justify-between text-[10px] text-base-content/40">
        <span>{{ firstDateLabel }} · UTC</span>
        <span>{{ lastDateLabel }} · UTC</span>
      </div>

      <details class="status-history-details mt-3 text-xs">
        <summary class="cursor-pointer text-xs font-medium text-base-content/55 hover:text-base-content">
          Day by day
        </summary>
        <div class="mt-2 overflow-x-auto rounded-lg border border-base-300/70">
          <table class="status-history-table w-full text-left text-[11px]">
            <thead>
              <tr class="bg-base-200/60 text-base-content/55">
                <th scope="col" class="px-2 py-1.5 font-semibold">Date (UTC)</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Tracked</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Operational</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Degraded</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Partial</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Major</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Maintenance</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Unknown</th>
                <th scope="col" class="px-2 py-1.5 font-semibold">Worst</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="day in visibleDays" :key="`table-${day.date}`" class="border-t border-base-300/50">
                <th scope="row" class="whitespace-nowrap px-2 py-1.5 font-medium">
                  {{ day.date === today ? `Today (${day.date})` : day.date }}
                </th>
                <td class="whitespace-nowrap px-2 py-1.5 text-base-content/60">
                  {{ formatSpanSeconds(day.trackedSeconds) }} of 24h
                </td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'ok') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'degraded') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'partial') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'major') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'maintenance') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5">{{ daySecondsCell(day, 'unknown') }}</td>
                <td class="whitespace-nowrap px-2 py-1.5 text-base-content/60">
                  <template v-if="day.worst">
                    {{ statusMeta(day.worst).label }}<template v-if="day.approximate"> (approx.)</template>
                  </template>
                  <template v-else>No data</template>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
    </template>
  </section>
</template>
