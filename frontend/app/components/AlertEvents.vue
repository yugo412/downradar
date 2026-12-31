<script setup lang="ts">
// What an alert covers. The selection lives on the subscription, so every
// channel and target on the alert shares it. Incident events are vendor-level
// in the MVP and only offered for a source whose adapter can emit incidents.
const props = defineProps<{
  supportsIncidents: boolean
  // True when the alert watches only components; incidents still cover the
  // whole service, which the inline note explains.
  componentOnly?: boolean
}>()

const events = defineModel<string[]>('events', { required: true })

const rows = [
  {
    kind: 'status',
    label: 'Status changes',
    description: "Any move in the service's status, in either direction",
  },
  {
    kind: 'incident_opened',
    label: 'Incident opened',
    description: 'A new incident is reported on the status page',
  },
  {
    kind: 'incident_resolved',
    label: 'Incident resolved',
    description: 'An open incident is marked resolved',
  },
  {
    kind: 'incident_updates',
    label: 'Incident updates',
    description: 'Status or impact changes on an open incident. Off by default.',
  },
] as const

const API_KIND: Record<(typeof rows)[number]['kind'], string> = {
  status: 'status',
  incident_opened: 'incident_opened',
  incident_resolved: 'incident_resolved',
  incident_updates: 'incident_updated',
}

function checked(kind: (typeof rows)[number]['kind']) {
  return events.value.includes(API_KIND[kind])
}

function set(kind: (typeof rows)[number]['kind'], value: boolean) {
  const apiKind = API_KIND[kind]
  if (value) {
    if (!events.value.includes(apiKind)) events.value = [...events.value, apiKind]
  } else {
    events.value = events.value.filter((event) => event !== apiKind)
  }
}

const incidentsSelected = computed(
  () =>
    events.value.includes('incident_opened') ||
    events.value.includes('incident_resolved') ||
    events.value.includes('incident_updated'),
)
</script>

<template>
  <div class="mt-4 border-t border-base-300/70 pt-4">
    <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 px-1">
      <h3 class="text-sm font-semibold">Tell me about</h3>
      <p class="text-[11px] text-base-content/45">Applies to every channel on this alert</p>
    </div>

    <div class="mt-2 space-y-0.5">
      <label
        v-for="row in rows"
        :key="row.kind"
        class="target-row items-start"
        :class="!props.supportsIncidents && row.kind !== 'status' ? 'cursor-not-allowed opacity-55' : ''"
      >
        <input
          type="checkbox"
          class="checkbox checkbox-sm checkbox-primary mt-0.5"
          :data-event-kind="API_KIND[row.kind]"
          :checked="checked(row.kind)"
          :disabled="!props.supportsIncidents && row.kind !== 'status'"
          @change="set(row.kind, ($event.target as HTMLInputElement).checked)"
        >
        <span class="min-w-0 flex-1">
          <span class="flex flex-wrap items-center gap-1.5 text-sm font-medium">
            {{ row.label }}
            <span
              v-if="row.kind === 'incident_updates'"
              class="badge badge-soft badge-info badge-xs"
            >
              Beta
            </span>
          </span>
          <span class="mt-0.5 block text-[11px] leading-relaxed text-base-content/45">
            {{ row.description }}
          </span>
        </span>
      </label>
    </div>

    <p
      v-if="!props.supportsIncidents"
      class="mt-2 rounded-lg border border-base-300/70 bg-base-200/40 px-3 py-2 text-[11px] leading-relaxed text-base-content/55"
    >
      This service's status page does not publish incident history yet.
    </p>

    <p
      v-else-if="props.componentOnly && incidentsSelected"
      class="mt-2 rounded-lg border border-base-300/70 bg-base-200/40 px-3 py-2 text-[11px] leading-relaxed text-base-content/55"
    >
      Incidents cover the whole service, not only the components you picked.
    </p>
  </div>
</template>
