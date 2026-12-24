<script setup lang="ts">
import type { ComponentConfigDraft } from '~/types/api'

// The request half of one component, shared by the create form and the
// component page. The stored header values and credentials are never sent to
// the browser, so a blank value means "keep the saved one" when the row already
// has that header or credential.
const props = defineProps<{
  config: ComponentConfigDraft
  hasAuth?: boolean
}>()

function addHeader() {
  props.config.headers.push({ name: '', value: '' })
}

function removeHeader(index: number) {
  props.config.headers.splice(index, 1)
}
</script>

<template>
  <details class="group rounded-xl border border-base-300 bg-base-100 p-3">
    <summary
      class="flex cursor-pointer list-none items-center justify-between gap-2 text-sm font-medium [&::-webkit-details-marker]:hidden"
    >
      Request settings
      <AppIcon
        name="chevron-down"
        class="size-3.5 text-base-content/35 transition-transform group-open:rotate-180"
      />
    </summary>
    <p class="mt-1 text-xs leading-relaxed text-base-content/45">
      Method, headers, auth, body and this component's own interval. Header values and credentials
      are stored encrypted and are never shown again.
    </p>

    <div class="mt-3 grid gap-3 sm:grid-cols-3">
      <label class="block text-xs font-semibold text-base-content/65">
        Method
        <select v-model="config.method" class="select mt-1 h-9 w-full text-sm">
          <option value="GET">GET</option>
          <option value="POST">POST</option>
          <option value="HEAD">HEAD</option>
        </select>
      </label>

      <label class="block text-xs font-semibold text-base-content/65">
        Interval
        <select
          v-model.number="config.intervalSeconds"
          class="select mt-1 h-9 w-full text-sm"
        >
          <option v-for="option in MONITOR_INTERVALS" :key="option.seconds" :value="option.seconds">
            every {{ monitorIntervalOptionLabel(option.seconds) }}
          </option>
        </select>
      </label>

      <label class="block text-xs font-semibold text-base-content/65">
        Timeout (ms)
        <input
          v-model.number="config.timeoutMs"
          type="number"
          min="1"
          max="30000"
          class="input mt-1 h-9 w-full text-sm"
        />
      </label>
    </div>

    <div class="mt-3 grid gap-3 sm:grid-cols-2">
      <label class="block text-xs font-semibold text-base-content/65 sm:col-span-2">
        Auth
        <select v-model="config.authType" class="select mt-1 h-9 w-full text-sm">
          <option value="none">None</option>
          <option value="basic">Basic</option>
          <option value="bearer">Bearer token</option>
        </select>
      </label>

      <template v-if="config.authType === 'basic'">
        <label class="block text-xs font-semibold text-base-content/65">
          Username
          <input
            v-model="config.authUsername"
            type="text"
            class="input mt-1 h-9 w-full text-sm"
            autocomplete="off"
          />
        </label>
        <label class="block text-xs font-semibold text-base-content/65">
          Password
          <input
            v-model="config.authPassword"
            type="password"
            class="input mt-1 h-9 w-full text-sm"
            :placeholder="hasAuth ? 'Leave blank to keep the saved password' : ''"
            autocomplete="new-password"
          />
        </label>
      </template>

      <label v-if="config.authType === 'bearer'" class="block text-xs font-semibold text-base-content/65 sm:col-span-2">
        Bearer token
        <input
          v-model="config.authToken"
          type="password"
          class="input mt-1 h-9 w-full text-sm"
          :placeholder="hasAuth ? 'Leave blank to keep the saved token' : ''"
          autocomplete="new-password"
        />
      </label>
    </div>

    <div class="mt-3 border-t border-base-300/70 pt-3">
      <div class="flex items-center justify-between gap-2">
        <span class="text-xs font-semibold text-base-content/65">Custom headers</span>
        <button
          type="button"
          class="btn btn-text btn-xs h-7 gap-1 px-2 text-[11px] font-semibold text-primary"
          @click="addHeader"
        >
          <AppIcon name="plus" class="size-3" />
          Add header
        </button>
      </div>
      <p class="mt-1 text-[11px] leading-relaxed text-base-content/45">
        A header keeps its saved value when the field is left blank. Leave an existing header's
        value blank to keep it; remove the row to delete the header.
      </p>
      <div v-for="(header, index) in config.headers" :key="index" class="mt-2 flex items-end gap-2">
        <label class="block w-full text-xs font-semibold text-base-content/65">
          Name
          <input
            v-model="header.name"
            type="text"
            class="input mt-1 h-9 w-full font-mono text-sm"
            placeholder="X-Api-Key"
            maxlength="64"
          />
        </label>
        <label class="block w-full text-xs font-semibold text-base-content/65">
          Value
          <input
            v-model="header.value"
            type="text"
            class="input mt-1 h-9 w-full font-mono text-sm"
            placeholder="unchanged"
            maxlength="500"
            autocomplete="off"
          />
        </label>
        <button
          type="button"
          class="btn btn-text btn-sm h-9 shrink-0 px-2 text-error hover:bg-error/8"
          title="Remove header"
          @click="removeHeader(index)"
        >
          <AppIcon name="trash" class="size-3.5" />
          Remove
        </button>
      </div>
    </div>

    <template v-if="config.method === 'POST'">
      <label class="mt-3 block text-xs font-semibold text-base-content/65">
        Body
        <textarea
          v-model="config.body"
          class="textarea mt-1 w-full font-mono text-sm"
          rows="4"
          placeholder='{"ping": true}'
        />
      </label>
      <label class="mt-2 block text-xs font-semibold text-base-content/65 sm:w-1/2">
        Content type
        <select v-model="config.bodyType" class="select mt-1 h-9 w-full text-sm">
          <option value="application/json">application/json</option>
          <option value="text/plain">text/plain</option>
          <option value="application/x-www-form-urlencoded">application/x-www-form-urlencoded</option>
        </select>
      </label>
    </template>
  </details>
</template>
