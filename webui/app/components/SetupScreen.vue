<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'

const bridge = useBridge()
const group = ref({ invite: '', ownerKey: '', groupName: '' })
const starting = ref(false)
const answers = reactive({ displayName: bridge.name, sharedFolder: '' })
const state = ref<'editing' | 'connecting' | 'starting' | 'stuck'>('editing')
const error = ref('')

async function submit() {
  error.value = ''
  state.value = 'connecting'
  try {
    await bridge.submitSetup({ ...group.value, ...answers })
  } catch (e: any) {
    const why: string = e.body || "couldn't reach the app; is it still running?"
    error.value = why.charAt(0).toUpperCase() + why.slice(1)
    state.value = 'editing'
    return
  }
  // The app now restarts on this same address; load it once it answers.
  state.value = 'starting'
  if (await bridge.untilRestarted(0)) location.replace('/')
  else state.value = 'stuck'
}
</script>

<template>
  <main class="grid min-h-dvh bg-default text-default lg:grid-cols-[1fr_1.1fr]">
    <!-- your seat, which lights up as you fill in your name -->
    <div class="flex items-center justify-center bg-muted px-6 py-8">
      <div class="flex items-end gap-6 sm:gap-8" aria-hidden="true">
        <span class="seat max-sm:[--seat:3.25rem]" />
        <Seat
          :name="answers.displayName || '?'"
          :lit="!!answers.displayName.trim()"
          class="transition-colors duration-200 [--seat:6rem] sm:[--seat:8rem]"
        />
        <span class="seat max-sm:[--seat:3.25rem]" />
      </div>
    </div>

    <form class="mx-auto flex w-full max-w-md flex-col justify-center gap-6 px-6 py-8" @submit.prevent="submit">
      <div>
        <h1 class="text-3xl font-bold text-highlighted">{{ starting ? 'Start a group' : 'Join a group' }}</h1>
        <p class="mt-2 text-muted">Watch your own videos together with people you know.</p>
      </div>
      <GroupFields v-model="group" v-model:starting="starting" />
      <UFormField label="Your name" name="displayName" help="Shown to others in the group." required>
        <UInput v-model="answers.displayName" required maxlength="64" size="lg" class="w-full" />
      </UFormField>
      <UFormField
        label="Your videos"
        name="sharedFolder"
        hint="Optional"
        help="People must ask you before they can see them. You can change this later."
      >
        <div class="flex gap-2">
          <UInput v-model="answers.sharedFolder" placeholder="No folder chosen" autocomplete="off" size="lg" class="min-w-0 flex-1" />
          <FolderPicker @picked="(f) => (answers.sharedFolder = f)">
            <UButton label="Choose…" color="neutral" variant="outline" size="lg" />
          </FolderPicker>
        </div>
      </UFormField>

      <UAlert v-if="error" role="alert" color="error" variant="soft" icon="i-lucide-circle-alert" :description="error" />
      <UAlert
        v-if="state === 'stuck'"
        role="alert"
        color="warning"
        variant="soft"
        icon="i-lucide-circle-alert"
        description="Your settings are saved, but the app isn't answering. Close it and open it again."
      />

      <UButton
        type="submit"
        size="xl"
        block
        :loading="state === 'connecting' || state === 'starting'"
        :disabled="state !== 'editing'"
        :label="{ editing: starting ? 'Start group' : 'Join', connecting: 'Connecting…', starting: 'Starting…', stuck: 'Saved' }[state]"
      />
    </form>
  </main>
</template>
