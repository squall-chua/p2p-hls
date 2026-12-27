<script setup lang="ts">
import { useGroup } from '~/composables/useGroup'

defineProps<{ me: string }>()
const { peers, status } = useGroup()
</script>

<template>
  <ul class="flex flex-wrap gap-x-6 gap-y-6 pl-1" aria-label="Who's here">
    <li class="flex w-20 flex-col items-center gap-2">
      <Seat :name="me" :lit="status?.online" />
      <span class="w-full truncate text-center text-sm text-muted">You</span>
    </li>
    <li v-for="p in peers" :key="p.nodeId" class="w-20">
      <NuxtLink
        :to="`/peer/${p.nodeId}`"
        class="group flex flex-col items-center gap-2 rounded-lg"
        :title="`See ${p.displayName}'s videos`"
      >
        <Seat :name="p.displayName" lit />
        <span class="w-full truncate text-center text-sm font-medium text-highlighted group-hover:underline">
          {{ p.displayName || 'Unnamed' }}
        </span>
      </NuxtLink>
      <HostingBadge :node-id="p.nodeId" :name="p.displayName" class="mx-auto mt-2 flex" />
    </li>
    <li v-if="status?.canInvite" class="w-20">
      <InviteSeat :one-time="status.oneTimeUse" />
    </li>
  </ul>
</template>
