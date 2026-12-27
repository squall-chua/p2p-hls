<script setup lang="ts">
import { useBridge, type Update } from '~/composables/useBridge'

// Tells about a newer version. Restarting into it is up to the User: it stops the
// videos of everyone watching from here, so that takes a second press.
const bridge = useBridge()
const update = ref<Update | null>(null)
const busy = ref(false)
const warned = ref(false)
const failed = ref(false)
const load = async () => { update.value = await bridge.update().catch(() => update.value) }

async function install() {
  busy.value = true
  failed.value = false
  await load()
  if (update.value?.watched && !warned.value) {
    warned.value = true
    busy.value = false
    return
  }
  try {
    await bridge.installUpdate() // this program is gone in a moment
  } catch {
    failed.value = true
    busy.value = false
  }
}

let timer: ReturnType<typeof setInterval>
onMounted(() => { load(); timer = setInterval(load, 60_000) })
onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <section
    v-if="update?.version"
    aria-label="Update"
    class="mb-8 flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg bg-elevated px-4 py-3 sm:px-6"
  >
    <div class="min-w-0 flex-1 basis-60" role="status">
      <p class="font-medium text-highlighted">
        Version {{ update.version.slice(1) }} is {{ update.ready ? 'ready' : 'available' }}
      </p>
      <p v-if="failed" class="text-sm text-error">That didn't work. Close the app and open it again to update.</p>
      <p v-else-if="busy" class="text-sm text-muted">Updating. The app opens again by itself.</p>
      <p v-else-if="warned" class="text-sm text-warning">Someone is watching from you. Restarting stops their video.</p>
    </div>
    <UButton label="What's new" :to="update.notes" target="_blank" color="neutral" variant="ghost" />
    <UButton v-if="update.ready" :label="warned ? 'Restart anyway' : 'Restart to update'" :loading="busy" @click="install" />
    <UButton v-else label="Download" :to="update.notes" target="_blank" />
  </section>
</template>
