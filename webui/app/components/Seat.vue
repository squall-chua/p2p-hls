<script setup lang="ts">
import { initials } from '~/lib/people'

defineProps<{ name: string; lit?: boolean }>()
</script>

<template>
  <span class="seat" :class="{ 'seat-lit': lit }" aria-hidden="true">{{ initials(name) }}</span>
</template>
