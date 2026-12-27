<script setup lang="ts">
import { useBridge } from '~/composables/useBridge'
import { useGroup } from '~/composables/useGroup'
import { useRestart } from '~/composables/useRestart'

const bridge = useBridge()
const { groups, refreshGroups } = useGroup()
const { busy, error, apply } = useRestart()
const req = ref({ invite: '', ownerKey: '', groupName: '' })
const starting = ref(false)
const forgetError = ref('')

async function forget(id: string) {
  forgetError.value = ''
  try {
    await bridge.forgetGroup(id)
  } catch (e: any) {
    forgetError.value = e.body || "Couldn't do that. Try again."
  }
  await refreshGroups()
}
</script>

<template>
  <div class="max-w-3xl space-y-8">
    <section>
      <h1 class="text-3xl font-bold text-highlighted">Groups</h1>
      <p class="mt-2 max-w-prose text-muted">
        You're online in one group at a time. The others can't see you or your videos until you switch.
      </p>
      <ul class="mt-6 divide-y divide-default border-y border-default">
        <li v-for="g in groups" :key="g.id" class="flex min-h-16 items-center gap-3 py-3">
          <span class="min-w-0 flex-1 truncate font-medium text-highlighted">{{ g.name }}</span>
          <span v-if="g.current" class="px-2.5 text-sm text-muted">You're here</span>
          <template v-else>
            <ConfirmButton label="Forget" confirm="Forget now" :of="g.name" @confirmed="forget(g.id)" />
            <UButton
              label="Switch"
              :aria-label="`Switch to ${g.name}`"
              size="sm"
              :loading="busy === g.id"
              :disabled="!!busy"
              @click="apply(g.id, () => bridge.switchGroup(g.id), '/')"
            />
          </template>
        </li>
      </ul>
      <p v-if="forgetError" role="alert" class="mt-3 text-sm text-error">{{ forgetError }}</p>
    </section>

    <section class="max-w-md">
      <h2 class="text-xl font-bold text-highlighted">{{ starting ? 'Start a new group' : 'Join another group' }}</h2>
      <form class="mt-6 flex flex-col gap-6" @submit.prevent="apply('join', () => bridge.joinGroup(req), '/')">
        <GroupFields v-model="req" v-model:starting="starting" />
        <UButton
          type="submit"
          size="lg"
          class="self-start"
          :label="starting ? 'Start group' : 'Join'"
          :loading="busy === 'join'"
          :disabled="!!busy"
        />
      </form>
    </section>
    <UAlert v-if="error" role="alert" color="error" variant="soft" icon="i-lucide-circle-alert" :description="error" />
  </div>
</template>
