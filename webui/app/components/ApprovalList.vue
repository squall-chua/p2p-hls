<script setup lang="ts">
import { useBridge, type Approval } from '~/composables/useBridge'

defineProps<{ approvals: Approval[] }>()
const emit = defineEmits<{ changed: [] }>()

const bridge = useBridge()
const toast = useToast()
const revoking = ref('')

async function revoke(id: string) {
  revoking.value = id
  try {
    await bridge.revoke(id)
    toast.add({ title: 'Access revoked', icon: 'i-lucide-user-round-x', color: 'neutral' })
    emit('changed')
  } catch {
    toast.add({ title: 'Revoke failed', icon: 'i-lucide-triangle-alert', color: 'error' })
  } finally {
    revoking.value = ''
  }
}
</script>

<template>
  <div class="grid gap-2 sm:grid-cols-2">
    <div
      v-for="a in approvals"
      :key="a.nodeId"
      class="flex items-center gap-3 rounded-xl border border-default bg-elevated px-3 py-2.5"
    >
      <div class="min-w-0 flex-1">
        <p class="truncate text-sm font-medium text-highlighted">{{ a.displayName || 'Offline peer' }}</p>
        <p class="truncate font-mono text-xs text-muted">{{ a.nodeId }}</p>
      </div>
      <UButton
        label="Revoke"
        icon="i-lucide-user-round-x"
        color="error"
        variant="soft"
        size="sm"
        :loading="revoking === a.nodeId"
        @click="revoke(a.nodeId)"
      />
    </div>
  </div>
</template>
