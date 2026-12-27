<script setup lang="ts">
import { useBridge, type Folders } from '~/composables/useBridge'
import { useRestart } from '~/composables/useRestart'

const bridge = useBridge()
const current = ref<Folders | null>(null)
const { busy: saving, error, apply } = useRestart()

onMounted(async () => { current.value = await bridge.folders() })

const save = (folders: string[]) => apply('folders', () => bridge.setFolders(folders))
</script>

<template>
  <div class="max-w-3xl">
    <h1 class="text-3xl font-bold text-highlighted">My folders</h1>
    <p class="mt-2 max-w-prose text-muted">
      Videos in these folders appear in your library. Others see them only after you allow it, and the files stay on this
      computer.
    </p>

    <template v-if="current">
      <UAlert
        v-if="!current.canShare"
        class="mt-6"
        color="warning"
        variant="soft"
        icon="i-lucide-triangle-alert"
        title="ffmpeg is missing"
        description="You can watch others' videos, but yours won't appear until ffmpeg is installed. The Windows download includes it: extract the whole zip, not just the app."
      />
      <ul class="mt-6 divide-y divide-default border-y border-default">
        <li v-for="f in current.folders" :key="f" class="flex items-center gap-3 py-3">
          <UIcon name="i-lucide-folder" class="size-5 shrink-0 text-primary" />
          <span class="min-w-0 flex-1 truncate font-medium text-highlighted" :title="f">{{ f }}</span>
          <UButton
            label="Remove"
            :aria-label="`Remove ${f}`"
            color="neutral"
            variant="ghost"
            size="sm"
            :disabled="!!saving"
            @click="save(current.folders.filter((x) => x !== f))"
          />
        </li>
        <li v-if="!current.folders.length" class="py-6 text-muted">You aren't sharing anything yet.</li>
      </ul>
      <div class="mt-6 flex flex-wrap items-center gap-4">
        <FolderPicker @picked="(f) => save([...current!.folders, f])">
          <UButton label="Add a folder" icon="i-lucide-folder-plus" :loading="!!saving" />
        </FolderPicker>
        <p v-if="saving" role="status" class="text-sm text-muted">Restarting to apply this…</p>
      </div>
      <p v-if="error" role="alert" class="mt-3 text-sm text-error">{{ error }}</p>
    </template>
  </div>
</template>
