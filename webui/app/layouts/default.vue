<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'
import { useGroup } from '~/composables/useGroup'
import { useJoinParty } from '~/composables/useJoinParty'
import { useRestart } from '~/composables/useRestart'

const bridge = useBridge()
const group = useGroup()
const { status, requestCount, parties, groups } = group
const { busy, error, apply } = useRestart()
const closed = ref(false)
const ownWindow = !!(window as any).chrome?.webview // the app's own window rather than a browser

const links = computed(() => [
  { label: 'Watch', to: '/', live: parties.value.length > 0 },
  { label: 'People', to: '/people', count: requestCount.value },
  { label: 'My folders', to: '/folders' },
])

const currentGroup = computed(() => groups.value.find((g) => g.current)?.name ?? '')
const groupMenu = computed(() => [
  groups.value.map((g) => ({
    label: g.name,
    type: 'checkbox' as const,
    checked: g.current,
    onSelect: () => { if (!g.current) apply(g.id, () => bridge.switchGroup(g.id), '/') },
  })),
  [{ label: 'Join or start a group', icon: 'i-lucide-plus', to: '/groups' }],
])

// Say so when a party starts, wherever they are. The main page shows it by itself, and
// this layout isn't used while watching.
const toast = useToast()
const route = useRoute()
const { join } = useJoinParty()
const announced = useState<string[] | null>('announced', () => null) // null until first loaded
watch(parties, (now) => {
  const before = announced.value
  announced.value = now.map((p) => p.host + p.contentId)
  if (!before || route.path === '/') return
  for (const p of now.filter((p) => !before.includes(p.host + p.contentId))) {
    toast.add({
      title: `${p.hostName || 'Someone'} started a party`,
      description: p.title,
      icon: 'i-lucide-play',
      duration: 10_000,
      actions: [{ label: 'Join', onClick: () => { join(p.host, p.contentId) } }],
    })
  }
})

onMounted(group.start)
onBeforeUnmount(group.stop)

async function quit() {
  await bridge.quit()
  group.stop()
  closed.value = true
}
</script>

<template>
  <div v-if="closed" class="grid min-h-dvh place-items-center bg-default px-6 text-center text-default">
    <div>
      <h1 class="text-3xl font-bold text-highlighted">P2P HLS is closed</h1>
      <p class="mt-2 text-muted">You're offline and no longer sharing. You can close this window.</p>
    </div>
  </div>

  <div v-else class="min-h-dvh bg-default text-default">
    <header class="border-b border-default">
      <div class="mx-auto flex max-w-7xl flex-wrap items-center gap-x-6 gap-y-1 px-4 py-3 sm:px-6">
        <NuxtLink to="/" class="flex items-center gap-2" aria-label="P2P HLS, home">
          <img src="/favicon.svg" alt="" class="size-8">
          <span class="font-display text-lg font-bold text-highlighted max-sm:hidden">P2P HLS</span>
        </NuxtLink>
        <UDropdownMenu v-if="currentGroup" :items="groupMenu" :content="{ align: 'start' }" :ui="{ content: 'w-60' }">
          <UButton
            :label="currentGroup"
            :aria-label="`Group: ${currentGroup}. Switch group`"
            trailing-icon="i-lucide-chevrons-up-down"
            color="neutral"
            variant="outline"
            :loading="!!busy"
            class="max-w-40 sm:max-w-52"
          />
        </UDropdownMenu>

        <nav class="order-last flex w-full gap-1 sm:order-none sm:w-auto" aria-label="Main">
          <NuxtLink
            v-for="l in links"
            :key="l.to"
            :to="l.to"
            class="flex items-center gap-2 rounded-lg px-3 py-2 text-sm font-medium text-muted hover:text-highlighted"
            exact-active-class="bg-accented !text-highlighted"
          >
            {{ l.label }}
            <span v-if="l.live" class="size-2 rounded-full bg-error"><span class="sr-only">A party is on</span></span>
            <UBadge v-if="l.count" color="error" size="sm" :aria-label="`${l.count} waiting`">{{ l.count }}</UBadge>
          </NuxtLink>
        </nav>

        <div class="ml-auto flex items-center gap-1">
          <span
            v-if="status"
            role="status"
            class="mr-2 flex items-center gap-2 text-sm"
            :class="status.online ? 'text-muted' : 'text-warning'"
          >
            <span class="size-2 rounded-full" :class="status.online ? 'bg-success' : 'bg-warning'" />
            <span class="max-sm:sr-only">{{ status.online ? 'Connected' : 'Offline' }}</span>
          </span>
          <ColorModeButton />
          <UPopover :content="{ align: 'end' }">
            <UButton icon="i-lucide-power" color="neutral" variant="ghost" size="sm" aria-label="Quit" />
            <template #content>
              <div class="flex w-64 flex-col gap-3 p-4">
                <p class="text-sm text-muted">
                  Quitting takes you offline and stops anyone watching from you.
                  {{ ownWindow ? 'Closing the window does the same; minimize it to stay online.' : 'Closing this page keeps you online.' }}
                </p>
                <UButton label="Quit P2P HLS" color="error" variant="soft" block @click="quit" />
              </div>
            </template>
          </UPopover>
        </div>
      </div>
    </header>

    <main class="mx-auto max-w-7xl px-4 py-8 sm:px-6 sm:py-8">
      <UpdateNotice />
      <UAlert
        v-if="status && !status.online"
        color="warning"
        variant="soft"
        icon="i-lucide-wifi-off"
        :description="status.error"
        class="mb-8"
      />
      <UAlert v-if="error" role="alert" color="error" variant="soft" icon="i-lucide-circle-alert" :description="error" class="mb-8" />
      <slot />
    </main>
  </div>
</template>
