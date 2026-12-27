<script setup lang="ts">
import { initialPath, childrenAt, titlesUnder, type TreeTitle } from '~/lib/libraryTree'

interface BrowserTitle extends TreeTitle {
  contentId: string
  durationMs: number
  partyLive: boolean
  partyViewers: number
  thumbnail?: string
  pendingId?: string // instead of a contentId, until the app has read the file
}

const props = defineProps<{
  titles: BrowserTitle[]
  baseLabel: string
  thumbnailFor?: (t: BrowserTitle) => string
  linkFor: (t: BrowserTitle) => string
  opening?: string // pendingId of the one the User is waiting for
}>()
defineEmits<{ prepare: [title: BrowserTitle] }>()

const path = ref<string[]>(initialPath(props.titles))

// Auto-enter the single root once Titles first arrive (they load async), but do
// NOT reset the user's navigation on later live-refetches of the same library.
let pinned = props.titles.length > 0
watch(
  () => props.titles,
  (next) => {
    if (!pinned && next.length) {
      path.value = initialPath(next)
      pinned = true
    }
  },
)

const view = computed(() => childrenAt(props.titles, path.value))
const crumbs = computed(() => [props.baseLabel, ...path.value])

function goTo(index: number) {
  // crumb 0 is the base label (empty path); deeper crumbs slice the path.
  path.value = path.value.slice(0, index)
}
function enter(folder: string) {
  path.value = [...path.value, folder]
}
function thumbOf(t: BrowserTitle): string {
  if (t.pendingId) return ''
  return props.thumbnailFor ? props.thumbnailFor(t) : (t.thumbnail ?? '')
}

// Each Folder card shows its item count and the first thumbnail in its subtree, or a
// mosaic of the first four (glyph fallback when none are available).
const folderCards = computed(() =>
  view.value.folders.map((name) => {
    const under = titlesUnder(props.titles, [...path.value, name])
    const covers = under.map(thumbOf).filter(Boolean)
    return {
      name,
      count: under.length,
      previews: covers.slice(0, covers.length < 4 ? 1 : 4),
    }
  }),
)

// A missing/broken preview thumbnail just reveals the tinted cell behind it.
function onPreviewError(e: Event) {
  ;(e.target as HTMLImageElement).style.visibility = 'hidden'
}
</script>

<template>
  <div>
    <nav v-if="crumbs.length > 1 && (path.length > 1 || view.folders.length)" class="mb-4 flex flex-wrap items-center gap-1 text-sm" aria-label="Folders">
      <template v-for="(crumb, i) in crumbs" :key="i">
        <button
          v-if="i < crumbs.length - 1"
          type="button"
          class="cursor-pointer rounded px-1 text-muted underline-offset-4 hover:text-highlighted hover:underline"
          @click="goTo(i)"
        >
          {{ crumb }}
        </button>
        <span v-else class="px-1 font-semibold text-highlighted" aria-current="page">{{ crumb }}</span>
        <UIcon v-if="i < crumbs.length - 1" name="i-lucide-chevron-right" class="size-3.5 text-dimmed" />
      </template>
    </nav>

    <div
      v-if="view.folders.length || view.titles.length"
      class="grid grid-cols-1 gap-x-6 gap-y-8 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
    >
      <button
        v-for="f in folderCards"
        :key="'f:' + f.name"
        type="button"
        class="group flex cursor-pointer flex-col text-left"
        @click="enter(f.name)"
      >
        <span class="relative block aspect-video w-full overflow-hidden rounded-lg bg-accented">
          <span v-if="f.previews.length" class="grid size-full gap-0.5" :class="{ 'grid-cols-2 grid-rows-2': f.previews.length > 1 }">
            <span v-for="src in f.previews" :key="src" class="relative overflow-hidden bg-muted">
              <img
                :src="src"
                alt=""
                loading="lazy"
                class="absolute inset-0 size-full object-cover"
                @error="onPreviewError"
              >
            </span>
          </span>
          <span v-else class="grid size-full place-items-center text-dimmed">
            <UIcon name="i-lucide-folder" class="size-9" />
          </span>
        </span>
        <span class="mt-3 flex w-full items-center gap-2 font-medium text-highlighted group-hover:underline" :title="f.name">
          <UIcon name="i-lucide-folder" class="size-4 shrink-0 text-primary" />
          <span class="truncate">{{ f.name }}</span>
        </span>
        <span class="mt-1 text-sm text-muted">{{ f.count }} {{ f.count === 1 ? 'video' : 'videos' }}</span>
      </button>

      <TitleCard
        v-for="t in view.titles"
        :key="t.pendingId || t.contentId"
        :pending="!!t.pendingId"
        :opening="!!t.pendingId && t.pendingId === opening"
        :title="t.displayTitle"
        :to="linkFor(t)"
        :duration-ms="t.durationMs"
        :live="t.partyLive"
        :viewers="t.partyViewers"
        :thumbnail="thumbOf(t)"
        @prepare="$emit('prepare', t)"
      >
        <template v-if="!t.pendingId" #actions>
          <slot name="actions" :title="t" />
        </template>
      </TitleCard>
    </div>

    <slot v-else name="empty" />
  </div>
</template>
