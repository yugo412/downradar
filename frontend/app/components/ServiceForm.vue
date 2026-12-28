<script setup lang="ts">
import type {
  AdminProfile,
  AdminService,
  ServicePayload,
  ServiceStatus,
  Visibility,
} from '~/types/api'

const props = withDefaults(
  defineProps<{
    initial?: AdminService | null
    profiles: AdminProfile[]
    categories?: string[]
    submitLabel?: string
    busy?: boolean
    error?: string
    showStatus?: boolean
    // Who the service is for is the caller's own choice on the add screen.
    showVisibility?: boolean
    // Only staff pick the adapter. A subscriber's page is offered to the
    // detection queue instead, which is what the API does with the empty field.
    canChooseProfile?: boolean
    // The address is corrected rather than kept, and it is staff's to correct.
    showSlug?: boolean
    // Only staff may put a service into a group; the picker autocompletes one.
    showGroup?: boolean
    // Creating a group inline is staff-only, like the picker itself.
    canCreateGroup?: boolean
  }>(),
  {
    initial: null,
    categories: () => [],
    submitLabel: 'Save',
    busy: false,
    error: '',
    showStatus: false,
    showVisibility: false,
    canChooseProfile: true,
    showSlug: false,
    showGroup: false,
    canCreateGroup: false,
  },
)

const emit = defineEmits<{
  submit: [payload: ServicePayload]
  cancel: []
}>()

// A datalist needs an id, and there is no reason to assume only one form is on
// the page.
const categoryListId = useId()

const name = ref(props.initial?.name ?? '')
const slug = ref(props.initial?.slug ?? '')
const url = ref(props.initial?.url ?? '')
const profile = ref(props.initial?.profile ?? '')
const category = ref(props.initial?.category ?? '')
const region = ref(props.initial?.region ?? '')
const logoUrl = ref(props.initial?.logoUrl ?? '')
const aliases = ref((props.initial?.aliases ?? []).join(', '))
const groupId = ref<number | null>(props.initial?.groupId ?? null)
const status = ref<ServiceStatus>(props.initial?.status ?? 'published')
// The row says who may see it, which is the answer to edit rather than a guess
// from the owner. Only a caller that never had one, such as the add form, falls
// back to the default: a row with an owner that says nothing is private, and a
// proposal is on its way to the catalogue.
const visibility = ref<Visibility>(
  props.initial?.visibility ??
    (props.initial?.ownerId && props.initial?.status !== 'proposed' ? 'private' : 'public'),
)

// A vendor is only polled when it has both a url and a profile, so the form
// insists on them for anything that is about to be published.
const publishing = computed(() => status.value === 'published')

const selectedProfile = computed(() => props.profiles.find((p) => p.name === profile.value))

// The default picker stays a list of platforms. A profile written for one
// vendor's own page is offered in the section below instead, so staff can still
// assign it without putting it in every vendor's picker.
const pickableProfiles = computed(() => props.profiles.filter((p) => p.visible))
const hiddenProfiles = computed(() => props.profiles.filter((p) => !p.visible))

// Detection runs on the page itself, so it is offered as a button rather than
// being done quietly: a wrong url or a platform without an adapter is worth
// seeing before anything is saved. Saving with the field empty does the same
// thing on the server.
const detecting = ref(false)
const detectError = ref('')
const detected = ref('')

async function detect() {
  detecting.value = true
  detectError.value = ''
  detected.value = ''

  try {
    const res = await $fetch<{ profile: AdminProfile }>('/api/v1/profiles/detect', {
      method: 'POST',
      body: { name: name.value, url: url.value },
    })
    profile.value = res.profile.name
    detected.value = res.profile.name
  } catch (err) {
    detectError.value = apiError(err, 'The profile could not be detected.')
  } finally {
    detecting.value = false
  }
}

function onSubmit() {
  emit('submit', {
    name: name.value,
    ...(props.showSlug ? { slug: slug.value.trim() } : {}),
    url: url.value,
    profile: props.canChooseProfile ? profile.value : '',
    category: category.value,
    region: region.value,
    logoUrl: logoUrl.value,
    aliases: aliases.value
      .split(',')
      .map((alias) => alias.trim())
      .filter(Boolean),
    ...(props.showStatus ? { status: status.value } : {}),
    // A caller who cannot choose is always private, and leaving the field out
    // is what tells the API to leave the ownership alone.
    ...(props.showVisibility ? { visibility: visibility.value } : {}),
    // Null is a real answer here: it takes the service out of its group. The
    // API ignores the field for a caller who is not staff.
    ...(props.showGroup ? { groupId: groupId.value } : {}),
  })
}
</script>

<template>
  <form class="space-y-5" @submit.prevent="onSubmit">
    <div>
      <h2 class="text-sm font-bold tracking-tight">Basics</h2>
      <p class="mt-1 text-xs text-base-content/45">The name and address people will see.</p>
    </div>

    <label class="block text-xs font-semibold text-base-content/65">
      Service name
      <input
        v-model="name"
        type="text"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="e.g. AWS N. Virginia (us-east-1)"
        maxlength="80"
        required
      />
    </label>

    <label v-if="showSlug" class="block text-xs font-semibold text-base-content/65">
      Address
      <input
        v-model="slug"
        type="text"
        class="input mt-1.5 h-10 w-full font-mono text-sm"
        maxlength="60"
        required
        @blur="slug = slugify(slug)"
      />
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        The last part of this service's page address. Changing it keeps no redirect, so the old
        address stops working.
      </span>
    </label>

    <div class="block text-xs font-semibold text-base-content/65">
      <label for="service-url">Status page URL</label>
      <div class="mt-1.5 flex gap-2">
        <input
          id="service-url"
          v-model="url"
          type="url"
          class="input h-10 w-full text-sm"
          placeholder="https://status.example.com"
          maxlength="300"
          :required="publishing"
        />
        <!-- Detection reads this address, so its button belongs with the field
             it reads rather than with the profile it fills in. -->
        <button
          v-if="canChooseProfile"
          type="button"
          class="btn btn-outline btn-sm h-10 shrink-0 gap-1.5 border-base-300 bg-base-100 px-3"
          :disabled="detecting || busy || !url"
          :title="
            url
              ? 'Try every profile in the detect queue on this page'
              : 'Enter a status page url first'
          "
          @click="detect"
        >
          <span v-if="detecting" class="loading loading-spinner loading-xs" />
          <AppIcon v-else name="zap" class="size-3.5" />
          Detect
        </button>
      </div>
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        The official status page, not the vendor's home page.
      </span>
    </div>

    <div class="grid gap-4 border-t border-base-300/70 pt-5 sm:grid-cols-2">
      <label class="block text-xs font-semibold text-base-content/65">
        Category
        <input
          v-model="category"
          type="text"
          class="input mt-1.5 h-10 w-full text-sm"
          placeholder="e.g. developer"
          maxlength="40"
          :list="categoryListId"
        />
        <datalist :id="categoryListId">
          <option v-for="c in categories" :key="c" :value="c" />
        </datalist>
        <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
          Pick one that is already used, or type a new one.
        </span>
      </label>

      <label class="block text-xs font-semibold text-base-content/65">
        Logo URL
        <input
          v-model="logoUrl"
          type="url"
          class="input mt-1.5 h-10 w-full text-sm"
          placeholder="https://example.com/logo.png"
          maxlength="500"
        />
      </label>
    </div>

    <label class="block text-xs font-semibold text-base-content/65">
      Region
      <input
        v-model="region"
        type="text"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="e.g. us-east-1, Frankfurt, Singapore"
        maxlength="60"
      />
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        Optional. A region code, city, country or continent, shown beside the name and matched by
        search. It is separate from the adapter endpoint.
      </span>
    </label>

    <label class="block text-xs font-semibold text-base-content/65">
      Search aliases
      <input
        v-model="aliases"
        type="text"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="some service down, some service status"
      />
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        Comma separated. Used by the site search.
      </span>
    </label>

    <div
      v-if="canChooseProfile || showGroup || showStatus"
      class="border-t border-base-300/70 pt-5"
    >
      <div class="flex items-center gap-2">
        <h2 class="text-sm font-bold tracking-tight">Monitoring</h2>
        <span class="badge badge-soft badge-secondary badge-xs">Staff only</span>
      </div>
      <p class="mt-1 text-xs text-base-content/45">
        Leave these alone unless the adapter needs something else.
      </p>
    </div>

    <div v-if="canChooseProfile" class="block text-xs font-semibold text-base-content/65">
      <span>Adapter profile</span>

      <div class="mt-1.5">
        <ProfilePicker
          v-model="profile"
          :profiles="pickableProfiles"
          :current="selectedProfile"
          search-label="Search profiles"
        />
      </div>

      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        Says how the status page is read. Leave it empty and the page is offered to the detect queue
        when you save; a page that nothing can read is still kept, it just is not polled.
      </span>
      <span v-if="detectError" role="alert" class="mt-1 block text-[11px] font-normal text-error">
        {{ detectError }}
      </span>
      <span
        v-else-if="detected"
        role="status"
        class="mt-1 block text-[11px] font-normal text-success"
      >
        {{ detected }} reads this page.
      </span>

      <div
        v-if="hiddenProfiles.length"
        class="mt-3 rounded-xl border border-base-300 bg-base-200/35 p-3"
      >
        <span class="block text-xs font-semibold text-base-content/65">Single-vendor profile</span>
        <div class="mt-1.5">
          <ProfilePicker
            v-model="profile"
            :profiles="hiddenProfiles"
            search-label="Search single-vendor profiles"
          />
        </div>
        <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
          Staff only. These profiles are not used by detection; pick one only when this service is
          that vendor's own page.
        </span>
      </div>
    </div>

    <GroupPicker
      v-if="showGroup"
      v-model="groupId"
      :initial-name="initial?.groupName ?? ''"
      :can-create="canCreateGroup"
    />

    <label v-if="showStatus" class="block text-xs font-semibold text-base-content/65">
      Status
      <select v-model="status" class="select mt-1.5 h-10 w-full text-sm">
        <option v-if="initial?.status === 'no_match'" value="no_match">
          No match: no profile could read the page yet
        </option>
        <option value="proposed">Proposed: waiting for a review</option>
        <option value="published">Published: live and polled</option>
        <option value="rejected">Rejected: kept for the record, never polled</option>
      </select>
    </label>

    <label
      v-if="showVisibility"
      class="block border-t border-base-300/70 pt-5 text-xs font-semibold text-base-content/65"
    >
      Visibility
      <select v-model="visibility" class="select mt-1.5 h-10 w-full text-sm">
        <option value="public">Public: listed on the site for everyone</option>
        <option value="private">Private: polled, but only you can see it</option>
      </select>
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        A private service is still checked, it just stays out of the catalogue.
      </span>
    </label>

    <p v-if="error" role="alert" class="field-error">{{ error }}</p>

    <div class="flex flex-wrap items-center gap-2 border-t border-base-300/70 pt-4">
      <button type="submit" class="btn btn-primary btn-sm h-10 gap-1.5 px-4" :disabled="busy">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        <AppIcon v-else name="check" class="size-3.5" />
        {{ submitLabel }}
      </button>
      <button
        type="button"
        class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
    </div>
  </form>
</template>
