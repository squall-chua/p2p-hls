<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'

const { needsSetup } = useBridge()
</script>

<template>
  <UApp>
    <SetupScreen v-if="needsSetup" />
    <NuxtLayout v-else>
      <NuxtPage />
    </NuxtLayout>
  </UApp>
</template>
