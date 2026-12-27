<script setup lang="ts">
import { useBridge, type CurrentParty } from '~/composables/useBridge'
import { useGroup } from '~/composables/useGroup'
import { useLiveData } from '~/composables/useLiveData'

const bridge = useBridge()
const { peers, status, requestCount, parties, nameOf } = useGroup()
const me = ref(bridge.name)
const library = ref<any[] | null>(null) // null until loaded
const sharing = ref(false)
const watching = ref<CurrentParty | null>(null)

async function refetch(kind = 'all') {
  if (kind === 'all' || kind === 'library') library.value = (await bridge.library()) ?? []
  if (kind === 'all' || kind === 'now-watching') watching.value = await bridge.currentParty()
}

// The one we are in has its own place.
const others = computed(() => parties.value.filter((p) => !(watching.value?.active && watching.value.host === p.host)))

const watchingLink = computed(() => {
  const w = watching.value
  return w?.active ? `/watch/${w.host}/${w.contentId}${w.role === 'host' ? '?party=1' : ''}` : ''
})

const headline = computed(() => {
  if (!status.value?.online) return "Who's here"
  const n = peers.value.length
  if (n === 0) return 'Just you for now'
  const [a, b] = peers.value.map((p) => p.displayName || 'Someone')
  if (n === 1) return `${a} is here`
  return n === 2 ? `${a} and ${b} are here` : `${n} others are here`
})

const live = useLiveData(refetch)
onMounted(async () => {
  live.start()
  me.value = (await bridge.resolveSelf()).displayName
  sharing.value = (await bridge.folders()).folders.length > 0
  await refetch()
})
onBeforeUnmount(live.stop)
</script>

<template>
  <div class="space-y-8">
    <section>
      <h1 class="text-3xl font-bold text-highlighted">{{ headline }}</h1>
      <SeatRow :me="me" class="mt-6" />
    </section>

    <section
      v-if="watching?.active"
      class="flex flex-wrap items-center gap-x-6 gap-y-4 rounded-lg bg-elevated px-4 py-4 sm:px-6"
    >
      <div class="min-w-0 flex-1 basis-60">
        <p class="flex items-center gap-2 text-sm font-medium text-muted">
          <span class="size-2 rounded-full bg-error" />
          {{ watching.role === 'host' ? 'Hosting' : 'In a party' }}, {{ watching.viewers }} watching
        </p>
        <p class="mt-1 truncate font-display text-2xl font-bold text-highlighted">
          {{ watching.title || `${nameOf(watching.host) || 'Someone'}'s party` }}
        </p>
      </div>
      <UButton :to="watchingLink" label="Resume" icon="i-lucide-play" size="lg" />
    </section>

    <PartyList v-if="others.length" :parties="others" />

    <NuxtLink
      v-if="requestCount"
      to="/people"
      class="flex items-center gap-3 rounded-lg bg-elevated px-4 py-4 font-medium text-highlighted hover:underline sm:px-6"
    >
      {{ requestCount === 1 ? 'Someone is' : `${requestCount} people are` }} asking to see your videos
      <UIcon name="i-lucide-arrow-right" class="size-4 text-primary" />
    </NuxtLink>

    <section>
      <h2 class="mb-4 text-2xl font-bold text-highlighted">Your library</h2>
      <LibraryPanel v-if="library" :titles="library" :sharing="sharing" />
    </section>
  </div>
</template>
