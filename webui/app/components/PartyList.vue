<script setup lang="ts">
import { useBridge, type Party } from '~/composables/useBridge'
import { useJoinParty } from '~/composables/useJoinParty'

defineProps<{ parties: Party[] }>()
const bridge = useBridge()
const { joining, join } = useJoinParty()

// A missing poster just reveals the tinted box behind it.
const hide = (e: Event) => { (e.target as HTMLElement).style.visibility = 'hidden' }
</script>

<template>
  <section aria-labelledby="watching-now">
    <h2 id="watching-now" class="mb-4 flex items-center gap-2 text-2xl font-bold text-highlighted">
      <span class="size-2.5 rounded-full bg-error" aria-hidden="true" />
      Watching now
    </h2>
    <ul class="grid gap-3">
      <li
        v-for="p in parties"
        :key="p.host + p.contentId"
        class="flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg bg-elevated p-3 sm:pr-6"
      >
        <span class="aspect-video w-28 shrink-0 overflow-hidden rounded-md bg-accented sm:w-40">
          <img :src="bridge.thumbURL(p.host, p.contentId)" alt="" class="size-full object-cover" @error="hide">
        </span>
        <div class="min-w-0 flex-1 basis-40">
          <p class="line-clamp-2 break-words font-medium text-highlighted" :title="p.title">{{ p.title || 'A video' }}</p>
          <p class="mt-1 text-sm text-muted">{{ p.hostName || 'Someone' }}'s party{{ p.viewers ? `, ${p.viewers} watching` : '' }}</p>
        </div>
        <UButton
          label="Join"
          icon="i-lucide-play"
          size="lg"
          :aria-label="`Join ${p.hostName || 'someone'}'s party`"
          :loading="joining === p.host"
          @click="join(p.host, p.contentId)"
        />
      </li>
    </ul>
  </section>
</template>
