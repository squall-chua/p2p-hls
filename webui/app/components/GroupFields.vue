<script setup lang="ts">
import type { GroupRequest } from '~/composables/useBridge'

// How to get into a group: with an invite, or by starting one with the owner key.
const req = defineModel<GroupRequest>({ required: true })
const starting = defineModel<boolean>('starting', { default: false })

// Only what is on screen counts.
function toggle() {
  starting.value = !starting.value
  Object.assign(req.value, { invite: '', ownerKey: '', groupName: '' })
}
</script>

<template>
  <UFormField v-if="!starting" label="Invite code" name="invite" help="Paste the code or link you were sent." required>
    <UInput v-model="req.invite" required autofocus autocomplete="off" spellcheck="false" size="lg" class="w-full" />
  </UFormField>
  <template v-else>
    <UFormField label="Group name" name="groupName" help="Everyone you invite sees this." required>
      <UInput v-model="req.groupName" required autofocus maxlength="64" autocomplete="off" size="lg" class="w-full" />
    </UFormField>
    <UFormField label="Owner key" name="ownerKey" help="The key set on your server. It isn't saved on this computer." required>
      <UInput v-model="req.ownerKey" type="password" required autocomplete="off" size="lg" class="w-full" />
    </UFormField>
  </template>
  <p class="-mt-2 text-sm text-muted">
    {{ starting ? 'Were you invited?' : 'Do you run the server?' }}
    <button type="button" class="cursor-pointer rounded font-medium text-primary underline underline-offset-4" @click="toggle">
      {{ starting ? 'Join with an invite' : 'Start a new group' }}
    </button>
  </p>
</template>
