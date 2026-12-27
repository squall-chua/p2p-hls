<script setup lang="ts">
import { useBridge, type Invite } from '~/composables/useBridge'

defineProps<{ oneTime: boolean }>()

const bridge = useBridge()
const invite = ref<Invite | null>(null)
const error = ref('')
const loading = ref(false)
const copied = ref('')

async function create() {
  loading.value = true
  error.value = ''
  copied.value = ''
  try {
    invite.value = await bridge.createInvite()
  } catch (e: any) {
    error.value = e.body || "Couldn't create an invite. Try again."
  } finally {
    loading.value = false
  }
}

async function copy(text: string) {
  await navigator.clipboard.writeText(text)
  copied.value = text
}

// A one-time link is for one person, so don't offer the last one again.
function reset(open: boolean) {
  if (!open) return
  invite.value = null
  error.value = ''
}
</script>

<template>
  <UPopover @update:open="reset">
    <button type="button" class="group flex w-20 cursor-pointer flex-col items-center gap-2 rounded-lg">
      <span class="seat seat-free transition-colors group-hover:border-primary group-hover:text-highlighted">
        <UIcon name="i-lucide-plus" class="size-6" />
      </span>
      <span class="text-center text-sm text-muted group-hover:text-highlighted">Invite</span>
    </button>
    <template #content>
      <div class="flex w-80 max-w-[90vw] flex-col gap-3 p-4">
        <h2 class="text-lg font-bold text-highlighted">Invite someone</h2>
        <p class="text-sm text-muted">
          {{ oneTime
            ? 'Each invite lets one person join and stops working after 7 days. Make one for each person.'
            : 'Send this link privately. Anyone who has it can join your group and see who is online.' }}
        </p>
        <template v-if="invite">
          <UFormField label="Invite link" :help="invite.code && 'Opens a page that explains how to get the app.'">
            <UInput :model-value="invite.link" readonly class="w-full" @focus="($event.target as HTMLInputElement).select()" />
          </UFormField>
          <UButton
            :label="copied === invite.link ? 'Copied' : 'Copy link'"
            :icon="copied === invite.link ? 'i-lucide-check' : 'i-lucide-copy'"
            block
            @click="copy(invite.link)"
          />
          <UButton
            v-if="invite.code"
            :label="copied === invite.code ? 'Copied' : 'Copy only the code'"
            :icon="copied === invite.code ? 'i-lucide-check' : 'i-lucide-ticket'"
            color="neutral"
            variant="soft"
            block
            @click="copy(invite.code)"
          />
          <UButton v-if="oneTime" label="Create another" color="neutral" variant="ghost" block :loading="loading" @click="create" />
        </template>
        <UButton v-else label="Create invite" :loading="loading" block @click="create" />
        <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>
      </div>
    </template>
  </UPopover>
</template>
