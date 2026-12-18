<script setup lang="ts">
import type { ComponentConfigDraft } from '~/types/api'

// The request half of one component, shared by the create form and the
// component page. The stored header values and credentials are never sent to
// the browser, so a blank value means "keep the saved one" when the row already
// has that header or credential.
const props = defineProps<{
  config: ComponentConfigDraft
  hasAuth?: boolean
  monitorIntervalSeconds: number
}>()

function addHeader() {
  props.config.headers.push({ name: '', value: '' })
}

function removeHeader(index: number) {
  props.config.headers.splice(index, 1)
}
</script>

<template>
  <details class="rounded-box border border-base-300 p-3">
    <summary class="cursor-pointer text-sm font-medium">Request settings</summary>
    <p class="mt-1 text-xs opacity-60">
      Method, headers, auth, body and this component's own interval. Header values and credentials
      are stored encrypted and are never shown again.
    </p>

    <div class="mt-3 grid gap-3 sm:grid-cols-3">
      <label class="form-control w-full">
        <span class="label-text mb-1 text-xs">Method</span>
        <select v-model="config.method" class="select select-bordered select-sm w-full">
          <option value="GET">GET</option>
          <option value="POST">POST</option>
          <option value="HEAD">HEAD</option>
        </select>
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 text-xs">Interval</span>
        <select
          v-model.number="config.intervalSeconds"
          class="select select-bordered select-sm w-full"
        >
          <option :value="0">
            Follow monitor ({{ monitorIntervalLabel(monitorIntervalSeconds) }})
          </option>
          <option v-for="option in MONITOR_INTERVALS" :key="option.seconds" :value="option.seconds">
            every {{ monitorIntervalOptionLabel(option.seconds) }}
          </option>
        </select>
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 text-xs">Timeout (ms)</span>
        <input
          v-model.number="config.timeoutMs"
          type="number"
          min="1"
          max="30000"
          class="input input-bordered input-sm w-full"
        />
      </label>
    </div>

    <div class="mt-3 grid gap-3 sm:grid-cols-2">
      <label class="form-control w-full">
        <span class="label-text mb-1 text-xs">Auth</span>
        <select v-model="config.authType" class="select select-bordered select-sm w-full">
          <option value="none">None</option>
          <option value="basic">Basic</option>
          <option value="bearer">Bearer token</option>
        </select>
      </label>

      <template v-if="config.authType === 'basic'">
        <label class="form-control w-full">
          <span class="label-text mb-1 text-xs">Username</span>
          <input
            v-model="config.authUsername"
            type="text"
            class="input input-bordered input-sm w-full"
            autocomplete="off"
          />
        </label>
        <label class="form-control w-full sm:col-span-1">
          <span class="label-text mb-1 text-xs">Password</span>
          <input
            v-model="config.authPassword"
            type="password"
            class="input input-bordered input-sm w-full"
            :placeholder="hasAuth ? 'Leave blank to keep the saved password' : ''"
            autocomplete="new-password"
          />
        </label>
      </template>

      <label v-if="config.authType === 'bearer'" class="form-control w-full sm:col-span-2">
        <span class="label-text mb-1 text-xs">Bearer token</span>
        <input
          v-model="config.authToken"
          type="password"
          class="input input-bordered input-sm w-full"
          :placeholder="hasAuth ? 'Leave blank to keep the saved token' : ''"
          autocomplete="new-password"
        />
      </label>
    </div>

    <div class="mt-3">
      <div class="flex items-center justify-between gap-2">
        <span class="text-xs font-medium">Custom headers</span>
        <button type="button" class="link text-xs" @click="addHeader">Add header</button>
      </div>
      <p class="mt-1 text-xs opacity-60">
        A header keeps its saved value when the field is left blank. Leave an existing header's
        value blank to keep it; remove the row to delete the header.
      </p>
      <div v-for="(header, index) in config.headers" :key="index" class="mt-2 flex items-end gap-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 text-xs">Name</span>
          <input
            v-model="header.name"
            type="text"
            class="input input-bordered input-sm w-full font-mono"
            placeholder="X-Api-Key"
            maxlength="64"
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 text-xs">Value</span>
          <input
            v-model="header.value"
            type="password"
            class="input input-bordered input-sm w-full font-mono"
            placeholder="unchanged"
            maxlength="500"
            autocomplete="new-password"
          />
        </label>
        <button
          type="button"
          class="btn btn-ghost btn-sm shrink-0 text-error"
          title="Remove header"
          @click="removeHeader(index)"
        >
          Remove
        </button>
      </div>
    </div>

    <template v-if="config.method === 'POST'">
      <label class="form-control mt-3 w-full">
        <span class="label-text mb-1 text-xs">Body</span>
        <textarea
          v-model="config.body"
          class="textarea textarea-bordered w-full font-mono text-sm"
          rows="4"
          placeholder='{"ping": true}'
        />
      </label>
      <label class="form-control mt-2 w-full sm:w-1/2">
        <span class="label-text mb-1 text-xs">Content type</span>
        <select v-model="config.bodyType" class="select select-bordered select-sm w-full">
          <option value="application/json">application/json</option>
          <option value="text/plain">text/plain</option>
          <option value="application/x-www-form-urlencoded">application/x-www-form-urlencoded</option>
        </select>
      </label>
    </template>
  </details>
</template>
