<script setup lang="ts">
import { formatTime } from '~/lib/actuator'

const props = defineProps<{
  title: string
  to: string
  durationMs?: number
  live?: boolean
  viewers?: number
  thumbnail?: string
  pending?: boolean // can't be linked to yet; pressing it asks for it to be prepared
  opening?: boolean
}>()
defineEmits<{ prepare: [] }>()

const failed = ref(false)
const duration = computed(() => (props.durationMs ? formatTime(props.durationMs / 1000) : ''))
</script>

<template>
  <article class="flex flex-col">
    <button
      v-if="pending"
      type="button"
      :aria-label="`Watch ${title}`"
      :aria-busy="opening"
      class="group relative grid aspect-video w-full cursor-pointer place-items-center rounded-lg bg-muted text-dimmed"
      @click="$emit('prepare')"
    >
      <UIcon v-if="opening" name="i-lucide-loader-circle" class="size-9 animate-spin text-primary" />
      <UIcon v-else name="i-lucide-play" class="size-9 group-hover:text-primary" />
      <span class="absolute bottom-2 left-3 text-xs">{{ opening ? 'Opening…' : 'Not ready yet' }}</span>
    </button>
    <NuxtLink v-else :to="to" :aria-label="`Watch ${title}`" class="group relative block aspect-video overflow-hidden rounded-lg bg-accented">
      <img
        v-if="thumbnail && !failed"
        :src="thumbnail"
        alt=""
        loading="lazy"
        class="size-full object-cover"
        @error="failed = true"
      >
      <span v-else class="grid size-full place-items-center text-dimmed">
        <UIcon name="i-lucide-clapperboard" class="size-9" />
      </span>
      <span class="absolute inset-0 grid place-items-center bg-black/45 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
        <UIcon name="i-lucide-play" class="size-12 text-bulb-400" />
      </span>
      <span
        v-if="live"
        class="absolute left-2 top-2 inline-flex items-center gap-1.5 rounded-md bg-red-700 px-2 py-1 text-xs font-semibold text-white"
      >
        <span class="size-1.5 rounded-full bg-white" />
        Party <span class="font-normal">{{ viewers ?? 0 }} watching</span>
      </span>
      <span v-if="duration" class="absolute bottom-2 right-2 rounded bg-black/75 px-1.5 py-0.5 text-xs font-medium tabular-nums text-white">
        {{ duration }}
      </span>
    </NuxtLink>
    <div class="mt-3 flex items-start justify-between gap-3">
      <h3 class="line-clamp-2 min-w-0 break-words font-medium text-highlighted" :title="title">{{ title }}</h3>
      <div class="shrink-0"><slot name="actions" /></div>
    </div>
  </article>
</template>
