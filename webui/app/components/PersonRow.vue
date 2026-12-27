<script setup lang="ts">
import { shortId } from '~/lib/people'

defineProps<{ nodeId: string; name: string; online?: boolean; note?: string }>()
</script>

<template>
  <li class="flex flex-wrap items-center gap-x-4 gap-y-3 py-4">
    <Seat :name="name" :lit="online" class="mx-1 [--seat:2.5rem]" />
    <div class="min-w-0 flex-1">
      <p class="flex items-center gap-2 font-medium text-highlighted">
        <span class="truncate">{{ name || 'Unnamed' }}</span>
        <slot name="badge" />
        <HostingBadge :node-id="nodeId" :name="name" />
      </p>
      <p class="flex gap-3 text-sm text-muted">
        <span class="truncate" :title="note">{{ note || (online ? 'Online' : 'Offline') }}</span>
        <span class="shrink-0" :title="nodeId">ID {{ shortId(nodeId) }}</span>
      </p>
    </div>
    <div class="flex shrink-0 gap-2"><slot /></div>
  </li>
</template>
