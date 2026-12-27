<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'
import { useGroup } from '~/composables/useGroup'
import { useJoinParty } from '~/composables/useJoinParty'
import { applyLiveParties } from '~/lib/liveParties'
import { shortId } from '~/lib/people'

interface TitleView {
  contentId: string
  displayTitle: string
  durationMs: number
  partyLive: boolean
  partyViewers: number
  relDir: string
  rootLabel: string
}

const route = useRoute()
const bridge = useBridge()
const toast = useToast()
const id = route.params.id as string

const titles = ref<TitleView[]>([])
const { peers, nameOf } = useGroup()
const name = computed(() => nameOf(id))
const who = computed(() => name.value || 'them')
const online = computed(() => peers.value.some((p) => p.nodeId === id))
const denied = ref(false)
const failed = ref(false)
const requested = ref(false)
const message = ref('')
const loading = ref(true)
const requesting = ref(false)
const { joining, join } = useJoinParty()
// The video of their party, which may be several folders down, also goes on top.
const live = computed(() => titles.value.filter((t) => t.partyLive).map((t) => (
  { host: id, hostName: name.value, contentId: t.contentId, title: t.displayTitle, viewers: t.partyViewers })))

async function load() {
  loading.value = true
  failed.value = false
  try {
    titles.value = await bridge.catalog(id)
    denied.value = false
  } catch (e: any) {
    if (e?.status === 403) denied.value = true
    else failed.value = true
  } finally {
    loading.value = false
  }
}

async function request() {
  requesting.value = true
  try {
    await bridge.requestAccess(id, message.value)
    requested.value = true
    toast.add({ title: 'Request sent', icon: 'i-lucide-send', color: 'success' })
  } catch {
    toast.add({ title: 'Request failed', icon: 'i-lucide-triangle-alert', color: 'error' })
  } finally {
    requesting.value = false
  }
}

let pollTimer: ReturnType<typeof setInterval> | null = null
let polling = false

// While browsing an accessible library, poll the host's live-party status so a
// party the host starts (or ends) flips the "Join" button without a manual reload.
// Lightweight: viewer count only, no thumbnails (unlike a full catalog refetch).
async function pollLiveParties() {
  if (polling || denied.value || failed.value) return
  polling = true
  try {
    titles.value = applyLiveParties(titles.value, await bridge.liveParties(id))
  } catch { /* transient: keep last-known status */ } finally {
    polling = false
  }
}
function stopPolling() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null }
}

onMounted(async () => {
  await load()
  pollTimer = setInterval(() => { if (!document.hidden) pollLiveParties() }, 5000)
})
onBeforeUnmount(stopPolling)
</script>

<template>
  <div>
    <header class="mb-8 flex items-center gap-6">
      <Seat :name="name" :lit="online" class="ml-1" />
      <div class="min-w-0">
        <h1 class="truncate text-3xl font-bold text-highlighted">{{ name || 'Unnamed' }}</h1>
        <p class="mt-1 flex flex-wrap gap-x-3 text-muted">
          <span>{{ online ? 'Online' : 'Offline' }}</span>
          <span :title="id">ID {{ shortId(id) }}</span>
        </p>
      </div>
    </header>

    <PartyList v-if="live.length && !failed && !denied" :parties="live" class="mb-8" />

    <div v-if="loading" role="status" aria-label="Loading" class="grid grid-cols-1 gap-x-6 gap-y-8 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      <div v-for="n in 4" :key="n">
        <USkeleton class="aspect-video w-full rounded-lg" />
        <USkeleton class="mt-3 h-5 w-3/4" />
      </div>
    </div>

    <div v-else-if="failed" class="rounded-lg bg-muted px-6 py-8">
      <p class="text-lg font-medium text-highlighted">Couldn't connect to {{ who }}</p>
      <p class="mt-1 max-w-prose text-muted">
        They may have just gone offline. If it keeps happening while they're here, one of your networks is blocking direct
        connections; try another network, such as home Wi-Fi instead of mobile data.
      </p>
      <UButton label="Try again" class="mt-6" @click="load" />
    </div>

    <div v-else-if="denied" class="max-w-lg rounded-lg bg-muted px-6 py-8">
      <template v-if="requested">
        <h2 class="text-xl font-bold text-highlighted">You've asked {{ who }}</h2>
        <p class="mt-1 text-muted">Their videos appear here once they allow it.</p>
        <UButton label="Check again" color="neutral" variant="outline" class="mt-6" @click="load" />
      </template>
      <form v-else class="flex flex-col gap-4" @submit.prevent="request">
        <div>
          <h2 class="text-xl font-bold text-highlighted">Ask to see {{ who === 'them' ? 'their' : `${who}'s` }} videos</h2>
          <p class="mt-1 text-muted">They decide who can watch. You only need to ask once.</p>
        </div>
        <UFormField label="Message" name="message" hint="Optional">
          <UInput v-model="message" size="lg" class="w-full" />
        </UFormField>
        <UButton type="submit" label="Ask for access" size="lg" class="self-start" :loading="requesting" />
      </form>
    </div>

    <LibraryBrowser
      v-else
      :titles="titles"
      base-label="All folders"
      :thumbnail-for="(t) => bridge.thumbURL(id, t.contentId)"
      :link-for="(t) => `/watch/${id}/${t.contentId}`"
    >
      <template #actions="{ title: t }">
        <UButton
          v-if="t.partyLive"
          label="Join"
          size="sm"
          :aria-label="`Join party: ${t.displayTitle}`"
          :loading="!!joining"
          @click="join(id, t.contentId)"
        />
      </template>
      <template #empty>
        <p class="rounded-lg bg-muted px-6 py-8 text-muted">{{ name || 'This person' }} hasn't added any videos yet.</p>
      </template>
    </LibraryBrowser>
  </div>
</template>
