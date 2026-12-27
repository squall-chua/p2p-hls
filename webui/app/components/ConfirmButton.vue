<script setup lang="ts">
// A button for something hard to undo: the first press asks, the second does it.
const props = defineProps<{ label: string; confirm: string; of: string; loading?: boolean }>()
const emit = defineEmits<{ confirmed: [] }>()
const asking = ref(false)
watch(() => props.loading, (now) => { if (!now) asking.value = false })
</script>

<template>
  <UButton
    v-if="!asking"
    :label="label"
    :aria-label="`${label} ${of}`"
    color="error"
    variant="ghost"
    size="sm"
    @click="asking = true"
  />
  <template v-else>
    <UButton label="Cancel" color="neutral" variant="ghost" size="sm" @click="asking = false" />
    <UButton :label="confirm" color="error" size="sm" :loading="loading" @click="emit('confirmed')" />
  </template>
</template>
