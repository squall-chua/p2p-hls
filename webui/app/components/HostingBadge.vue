<script setup lang="ts">
import { useGroup } from '~/composables/useGroup'
import { useJoinParty } from '~/composables/useJoinParty'

// Shown for someone hosting a party we may join; pressing it joins.
const props = defineProps<{ nodeId: string; name: string }>()
const { parties } = useGroup()
const { joining, join } = useJoinParty()
const party = computed(() => parties.value.find((p) => p.host === props.nodeId))
</script>

<template>
  <UButton
    v-if="party"
    label="Hosting"
    size="xs"
    color="error"
    :aria-label="`Join ${name || 'their'}${name ? `'s` : ''} party`"
    :title="party.title"
    :loading="!!joining"
    @click="join(party.host, party.contentId)"
  />
</template>
