<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'

interface TitleView {
  contentId: string
  displayTitle: string
  durationMs: number
  partyLive: boolean
  partyViewers: number
  relDir: string
  rootLabel: string
  thumbnail?: string
  pendingId?: string
}

const props = defineProps<{ titles: TitleView[]; sharing: boolean }>()

const bridge = useBridge()
const toast = useToast()
const self = ref(bridge.nodeId)
const starting = ref<Set<string>>(new Set())

onMounted(async () => {
  self.value = (await bridge.resolveSelf()).nodeId
})

const thumbnailFor = (t: TitleView) => (self.value ? bridge.thumbURL(self.value, t.contentId) : '')

const pending = computed(() => props.titles.filter((t) => t.pendingId).length)
const opening = ref('')
onBeforeUnmount(() => { opening.value = '' })

// open waits until the app has read a video, then plays it, unless the User has
// picked another or left since.
async function open(pendingId: string) {
  opening.value = pendingId
  try {
    const contentId = await bridge.prepareTitle(pendingId)
    if (opening.value === pendingId) await navigateTo(`/watch/${self.value}/${contentId}`)
  } catch (e: any) {
    if (opening.value !== pendingId) return
    opening.value = ''
    toast.add({ title: "Can't open this video", description: e.body, icon: 'i-lucide-triangle-alert', color: 'error' })
  }
}

async function startParty(contentId: string) {
  starting.value = new Set(starting.value).add(contentId)
  try {
    const sid = self.value || (await bridge.resolveSelf()).nodeId
    await bridge.startParty(contentId)
    toast.add({ title: 'Party started', icon: 'i-lucide-party-popper', color: 'success' })
    await navigateTo(`/watch/${sid}/${contentId}?party=1`)
  } catch {
    toast.add({ title: 'Could not start party', icon: 'i-lucide-triangle-alert', color: 'error' })
  } finally {
    const next = new Set(starting.value)
    next.delete(contentId)
    starting.value = next
  }
}
</script>

<template>
  <p v-if="pending" role="status" class="mb-4 max-w-prose text-sm text-muted">
    Getting {{ pending }} {{ pending === 1 ? 'video' : 'videos' }} ready. Others can see each one once it's done. To watch
    one now, press it and it goes first.
  </p>
  <LibraryBrowser
    :opening="opening"
    :titles="titles"
    base-label="All folders"
    :thumbnail-for="thumbnailFor"
    :link-for="(t) => `/watch/${self}/${t.contentId}`"
    @prepare="(t) => open(t.pendingId!)"
  >
    <template #actions="{ title: t }">
      <UButton
        label="Start party"
        size="sm"
        variant="soft"
        :aria-label="`Start party: ${t.displayTitle}`"
        :loading="starting.has(t.contentId)"
        @click="startParty(t.contentId)"
      />
    </template>
    <template #empty>
      <div class="rounded-lg bg-muted px-6 py-8">
        <p class="text-lg font-medium text-highlighted">
          {{ sharing ? 'No videos here yet' : 'No folder shared yet' }}
        </p>
        <p class="mt-1 max-w-prose text-muted">
          {{ sharing
            ? 'New videos appear on their own once the app has gone through them. That can take a while for a large folder.'
            : 'Add a folder of videos to watch them here or start a party. You can also pick someone above and see theirs.' }}
        </p>
        <UButton to="/folders" :label="sharing ? 'Check my folders' : 'Add a folder'" class="mt-6" />
      </div>
    </template>
  </LibraryBrowser>
</template>
