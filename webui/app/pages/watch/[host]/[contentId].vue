<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'
import { useLiveData } from '~/composables/useLiveData'
import { attachPlayer, type Role } from '~/lib/player'
import { formatDrift, formatTime } from '~/lib/actuator'
import { MAX_LEVEL, volumeOf } from '~/lib/volume'
import { MAX_DANMAKU_LEN } from '~/lib/danmaku'
import { expandShortcodes, matchShortcodes, activeShortcodeToken } from '~/lib/emoji'

definePageMeta({ layout: 'theater' })

const route = useRoute()
const bridge = useBridge()
const toast = useToast()
const host = route.params.host as string
const cid = route.params.contentId as string
// Someone else's video is a party only if this node has joined one; otherwise you watch
// it alone. That, and in dev our own nodeId, has to be asked for, so onMounted decides.
const role = ref<Role>('solo')

const title = ref('')
const video = ref<HTMLVideoElement>()
const drift = ref(0)
// viewer-only playback progress, fed from the local <video> via attachPlayer.
const position = ref(0)
const duration = ref(0)
const hasDuration = computed(() => isFinite(duration.value) && duration.value > 0)
const progressPct = computed(() => (hasDuration.value ? Math.min(100, (position.value / duration.value) * 100) : 0))
const members = ref<any[]>([])
let handle: ReturnType<typeof attachPlayer> | null = null
let live: { start: () => void; stop: () => void } | null = null

async function refetchAudience() {
  try { members.value = await bridge.audience() } catch { /* ignore */ }
}

const overlay = ref<{ add: (d: { text: string; sender?: string }) => void }>()
const draft = ref('')
const danmakuInput = ref<HTMLInputElement>()
let lastSent = -Infinity // so the first one is never too soon

// The buttons over the video show while someone is moving, pressing or typing, then go.
const awake = ref(true)
let sleepTimer: ReturnType<typeof setTimeout> | undefined
function wake() {
  awake.value = true
  clearTimeout(sleepTimer)
  sleepTimer = setTimeout(() => { awake.value = false }, 3000)
}

// The message box is only there while it is being used. Closing it keeps the draft.
const chatOpen = ref(false)
let chatTimer: ReturnType<typeof setTimeout> | undefined
function openChat() {
  chatOpen.value = true
  keepChat()
  nextTick(() => danmakuInput.value?.focus())
}
function keepChat() {
  clearTimeout(chatTimer)
  chatTimer = setTimeout(closeChat, draft.value ? 10_000 : 5000)
}
function closeChat() {
  clearTimeout(chatTimer)
  chatOpen.value = false
  suggestions.value = []
}
function onChatBlur(e: FocusEvent) {
  if (!(e.currentTarget as HTMLElement).contains(e.relatedTarget as Node | null)) closeChat()
}

// The whole player goes full screen, not the video alone (which its own button would
// do): the Danmaku and the buttons are next to the video, not in it.
const stage = ref<HTMLElement>()
const isFull = ref(false)
function toggleFull(e?: Event) {
  // Pressed with the mouse, the button would keep the focus and take the next Space.
  if (e instanceof MouseEvent && e.detail) (document.activeElement as HTMLElement | null)?.blur()
  if (document.fullscreenElement) document.exitFullscreen()
  else stage.value?.requestFullscreen()
}

// One slider for the video's own volume and the boost above it, in percent. It follows
// the volume control in the video's own bar too.
let volume: ReturnType<typeof volumeOf> | undefined
const loudness = ref(100)
const showLoudness = () => { loudness.value = Math.round((volume?.level() ?? 1) * 100) }
function onLoudness(e: Event) {
  volume?.set(Number((e.target as HTMLInputElement).value) / 100)
  showLoudness()
}
onMounted(() => { volume = volumeOf(video.value!) })
onBeforeUnmount(() => volume?.close())

// The browser's own player reacts to some clicks and keys too, depending on what has
// the focus, so this only acts if that didn't. In a party the host plays for everyone.
function togglePlay() {
  const v = video.value
  if (!v || role.value === 'viewer') return
  const before = v.paused
  setTimeout(() => {
    if (v.paused !== before) return
    if (before) v.play().catch(() => {})
    else v.pause()
  })
}

const onFullChange = () => { isFull.value = !!document.fullscreenElement }

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Enter' && e.target !== danmakuInput.value) wake() // writing a message needs no buttons
  const onControl = (e.target as HTMLElement).closest?.('a, button, input')
  if (e.key === 'f' && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey && !onControl) toggleFull()
  if (e.key === ' ' && !e.repeat && !onControl) togglePlay()
  if (e.key !== 'Enter' || e.repeat || onControl || role.value === 'solo') return
  e.preventDefault()
  openChat()
}
onMounted(() => { window.addEventListener('keydown', onKey); wake() })
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  clearTimeout(sleepTimer)
  clearTimeout(chatTimer)
})

// Emoji typeahead: matches for the :shortcode being typed, and the highlighted row.
const suggestions = ref<Array<{ name: string; emoji: string }>>([])
const activeIdx = ref(0)

// Recompute the typeahead list from the token under the caret (empty if none).
function updateSuggestions(text: string, caret: number) {
  const tok = activeShortcodeToken(text, caret)
  suggestions.value = tok ? matchShortcodes(tok.query) : []
  activeIdx.value = 0
}

// Expand :shortcode: to emoji inline as the user types (Slack-style), keeping the
// caret stable. Skipped mid-IME-composition so it can't corrupt CJK candidates.
function onDraftInput(e: Event) {
  const el = e.target as HTMLInputElement
  const raw = el.value
  if ((e as InputEvent).isComposing) { draft.value = raw; suggestions.value = []; keepChat(); return }
  const caret = el.selectionStart ?? raw.length
  const head = expandShortcodes(raw.slice(0, caret))
  draft.value = head + expandShortcodes(raw.slice(caret))
  const newCaret = draft.value !== raw ? head.length : caret
  if (draft.value !== raw) nextTick(() => el.setSelectionRange(head.length, head.length))
  updateSuggestions(draft.value, newCaret)
  keepChat()
}

// Replace the :shortcode being typed with the chosen emoji and dismiss the list.
function acceptSuggestion(idx = activeIdx.value) {
  const s = suggestions.value[idx]
  const el = danmakuInput.value
  if (!s || !el) return
  const caret = el.selectionStart ?? draft.value.length
  const tok = activeShortcodeToken(draft.value, caret)
  if (!tok) return
  const before = draft.value.slice(0, tok.start)
  draft.value = before + s.emoji + draft.value.slice(caret)
  suggestions.value = []
  const pos = before.length + s.emoji.length
  nextTick(() => { el.focus(); el.setSelectionRange(pos, pos) })
}

// Keyboard nav for the typeahead; only swallows keys while the list is open, so a
// plain Enter (list closed) still submits the danmaku.
function onDanmakuKeydown(e: KeyboardEvent) {
  keepChat()
  if (e.isComposing) return
  if (suggestions.value.length === 0) {
    if (e.key === 'Escape') closeChat()
    return
  }
  const n = suggestions.value.length
  switch (e.key) {
    case 'ArrowDown': activeIdx.value = (activeIdx.value + 1) % n; e.preventDefault(); break
    case 'ArrowUp': activeIdx.value = (activeIdx.value - 1 + n) % n; e.preventDefault(); break
    case 'Enter':
    case 'Tab': acceptSuggestion(); e.preventDefault(); break
    case 'Escape': suggestions.value = []; e.preventDefault(); break
  }
}

function sendDanmaku() {
  const text = draft.value.trim()
  if (!text) { closeChat(); return }
  const now = performance.now()
  if (now - lastSent < 1000) return // client cooldown ~1/s (>= host bucket refill)
  if (!handle?.sendDanmaku(text)) {
    toast.add({ title: "Message not sent: the party's connection was lost", icon: 'i-lucide-triangle-alert', color: 'error' })
    return
  }
  lastSent = now
  draft.value = ''
  closeChat()
}

onMounted(async () => {
  const isSelf = host === (await bridge.resolveSelf()).nodeId
  if (isSelf) role.value = route.query.party ? 'host' : 'solo'
  else {
    const p = await bridge.currentParty()
    role.value = p.active && p.role === 'viewer' && p.host === host && p.contentId === cid ? 'viewer' : 'solo'
  }
  handle = attachPlayer({
    video: video.value!,
    src: bridge.streamURL(host, cid),
    role: role.value,
    wsURL: bridge.partyWSURL(),
    onDrift: (d) => (drift.value = d),
    onProgress: (pos, dur) => { position.value = pos; duration.value = dur },
    onDanmaku: (d) => overlay.value?.add(d),
  })
  const titles: Promise<any[]> = isSelf ? bridge.library() : bridge.catalog(host)
  titles.then((all) => { title.value = all.find((t) => t.contentId === cid)?.displayTitle ?? '' }, () => {})
  if (role.value !== 'solo') {
    refetchAudience()
    live = useLiveData(
      (kind) => { if (kind === 'audience') refetchAudience() },
      (type) => {
        if (type === 'party-ended' && role.value === 'viewer') {
          toast.add({ title: 'The host ended the party' })
          navigateTo('/')
        }
      },
    )
    live.start()
  }
})
onBeforeUnmount(() => {
  handle?.close()
  live?.stop()
})

async function leave() {
  try { await bridge.leaveParty() } finally { navigateTo('/') }
}
async function end() {
  try {
    await bridge.endParty()
    toast.add({ title: 'Party ended', icon: 'i-lucide-circle-stop', color: 'success' })
  } finally {
    navigateTo('/')
  }
}
</script>

<template>
  <div class="min-h-dvh">
    <main>
      <!-- player fills the full window; the 16:9 video letterboxes within it -->
      <div ref="stage" class="relative h-dvh w-full bg-black" @fullscreenchange="onFullChange" :class="{ 'cursor-none': !awake }" @pointermove="wake" @pointerdown="wake">
        <video
          ref="video"
          :controls="role !== 'viewer'"
          controlslist="nofullscreen"
          @volumechange="showLoudness"
          @click="togglePlay"
          @dblclick.prevent="toggleFull"
          class="h-full w-full bg-black object-contain"
        />

        <DanmakuOverlay ref="overlay" :class="awake ? 'top-12' : 'top-3'" />

        <!-- viewer-only ambient progress bar pinned to the player's bottom edge;
             always visible for at-a-glance progress -->
        <div
          v-if="role === 'viewer' && hasDuration"
          class="pointer-events-none absolute inset-x-0 bottom-0 z-10 h-1 bg-white/15"
        >
          <div class="h-full bg-bulb-400" :style="{ width: progressPct + '%' }" />
        </div>

        <!-- chrome overlaid on the player, while awake -->
        <div
          class="pointer-events-none absolute inset-x-3 top-3 z-10 flex items-start justify-between gap-2 transition-opacity duration-200"
          :class="awake ? 'opacity-100' : 'opacity-0'"
        >
          <!-- left: back + title + audience count; gives way to the buttons on the right -->
          <div class="flex min-w-0 items-center gap-2">
            <UButton
              to="/"
              icon="i-lucide-arrow-left"
              color="neutral"
              variant="ghost"
              size="sm"
              aria-label="Back"
              class="pointer-events-auto bg-black/75 text-white hover:bg-black/70 hover:text-white"
            />
            <div class="flex min-w-0 items-center gap-2 rounded-lg bg-black/75 px-3 py-1.5 max-sm:hidden">
              <span class="truncate text-sm font-semibold text-white">{{ title || 'Watching' }}</span>
              <span v-if="role !== 'solo'" class="flex shrink-0 items-center gap-1.5 text-sm text-white/80">
                <span class="size-1.5 rounded-full bg-red-500" />
                {{ members.length }} watching
              </span>
            </div>
          </div>

          <!-- right: sync status + actions -->
          <div class="flex shrink-0 items-center gap-2">
            <UButton
              :icon="isFull ? 'i-lucide-minimize' : 'i-lucide-maximize'"
              :aria-label="isFull ? 'Leave full screen' : 'Full screen'"
              title="Or press F"
              color="neutral"
              variant="ghost"
              size="sm"
              class="pointer-events-auto order-last bg-black/75 text-white hover:bg-black hover:text-white"
              @click="toggleFull"
            />
            <span
              v-if="role === 'viewer'"
              class="flex items-center gap-2 rounded-lg bg-black/75 px-3 py-1.5 text-sm max-sm:hidden"
            >
              <span class="size-2 rounded-full bg-success" />
              <span class="font-medium text-white">Synced</span>
              <span v-if="hasDuration" class="tabular-nums text-white/70 max-lg:hidden">{{ formatTime(position) }} / {{ formatTime(duration) }}</span>
              <span class="tabular-nums text-white/70 max-lg:hidden">{{ formatDrift(drift) }}</span>
            </span>
            <label class="pointer-events-auto flex h-7 items-center gap-2 rounded-lg bg-black/75 px-3 text-sm text-white">
              <UIcon :name="loudness ? 'i-lucide-volume-2' : 'i-lucide-volume-x'" class="size-4 shrink-0" />
              <!-- let go of with the mouse, it gives Space and the other keys back -->
              <input
                type="range"
                min="0"
                :max="MAX_LEVEL * 100"
                step="10"
                :value="loudness"
                aria-label="Volume"
                :aria-valuetext="`${loudness}%`"
                class="w-24 cursor-pointer accent-bulb-400 max-sm:w-14"
                @input="onLoudness"
                @pointerup="($event.target as HTMLElement).blur()"
              >
              <span class="w-10 text-right tabular-nums max-sm:hidden" :class="{ 'text-bulb-400': loudness > 100 }">{{ loudness }}%</span>
            </label>
            <UButton
              v-if="role !== 'solo'"
              label="Chat"
              icon="i-lucide-message-circle"
              color="neutral"
              variant="ghost"
              size="sm"
              title="Or press Enter"
              class="pointer-events-auto bg-black/75 text-white hover:bg-black hover:text-white"
              @click="openChat"
            />
            <UButton
              v-if="role === 'viewer'"
              label="Leave"
              icon="i-lucide-log-out"
              color="neutral"
              variant="solid"
              size="sm"
              class="pointer-events-auto"
              @click="leave"
            />
            <UButton
              v-else-if="role === 'host'"
              label="End party"
              icon="i-lucide-circle-stop"
              color="error"
              variant="solid"
              size="sm"
              class="pointer-events-auto"
              @click="end"
            />
          </div>
        </div>

        <!-- danmaku input: opened with the Chat button or Enter; goes once a message is
             sent or it isn't used. The host's sits above the video's own controls -->
        <div
          v-if="chatOpen"
          class="pointer-events-none absolute inset-x-0 z-20 flex justify-center"
          :class="role === 'host' ? 'bottom-20' : 'bottom-3'"
          @focusout="onChatBlur"
        >
          <form
            class="pointer-events-auto relative flex w-[min(80%,24rem)] items-center gap-2 rounded-lg bg-black/75 px-3 py-1.5 has-[input:focus]:outline-2 has-[input:focus]:outline-bulb-400"
            @submit.prevent="sendDanmaku"
          >
            <!-- emoji typeahead: opens upward from the input -->
            <ul
              v-if="suggestions.length"
              class="absolute bottom-full left-0 mb-2 max-h-56 w-64 overflow-auto rounded-lg border border-white/15 bg-black p-1 text-sm"
            >
              <li
                v-for="(s, i) in suggestions"
                :key="s.name"
                :class="['flex cursor-pointer items-center gap-2 rounded-lg px-2 py-1', i === activeIdx ? 'bg-white/15' : 'hover:bg-white/10']"
                @mousedown.prevent="acceptSuggestion(i)"
              >
                <span class="text-base leading-none">{{ s.emoji }}</span>
                <span class="text-white/80">:{{ s.name }}:</span>
              </li>
            </ul>
            <UIcon name="i-lucide-message-circle" class="size-4 shrink-0 text-white/70" />
            <input
              ref="danmakuInput"
              :value="draft"
              :maxlength="MAX_DANMAKU_LEN"
              placeholder="Say something… try :fire:"
              aria-label="Message everyone watching"
              class="min-w-0 flex-1 bg-transparent text-sm text-white placeholder:text-white/60 focus:outline-none"
              @input="onDraftInput"
              @keydown="onDanmakuKeydown"
              @blur="suggestions = []"
            />
            <button type="submit" class="shrink-0 cursor-pointer text-sm font-semibold text-bulb-400">Send</button>
          </form>
        </div>
      </div>
    </main>
  </div>
</template>
