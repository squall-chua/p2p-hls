<script setup lang="ts">
import { useBridge, type FolderEntry, type FolderListing } from '~/composables/useBridge'

const emit = defineEmits<{ picked: [path: string] }>()
const bridge = useBridge()
const open = ref(false)
const list = ref<FolderListing | null>(null)
const places = ref<FolderEntry[]>([])
const loading = ref('') // path being opened; a sleeping disk takes a while
const error = ref('')
const text = ref('')
const box = useTemplateRef('box')
const rows = useTemplateRef('rows')

const found = computed(() => {
  const want = text.value.trim().toLowerCase()
  return list.value?.folders.filter((f) => f.name.toLowerCase().includes(want)) ?? []
})
const isDrives = computed(() => list.value?.path === 'drives')

let latest = 0
async function go(path: string) {
  const mine = ++latest
  error.value = ''
  loading.value = path || 'first'
  try {
    const got = await bridge.browse(path)
    if (mine !== latest) return
    list.value = got
    if (got.places) places.value = got.places
    text.value = ''
    await nextTick()
    rows.value?.scrollTo(0, 0)
    box.value?.inputRef?.focus() // the row that was pressed is gone
  } catch (e: any) {
    if (mine === latest) error.value = e.body || "Couldn't open that folder."
  } finally {
    if (mine === latest) loading.value = ''
  }
}
watch(open, (now) => { if (now && !list.value) go('') })

// Explorer's "Copy as path" puts quotes around it.
const asPath = (s: string) => s.trim().replace(/^"(.*)"$/, '$1')
const isPath = (s: string) => /^([a-z]:([\\/]|$)|[\\/])/i.test(s)

function onPaste(e: ClipboardEvent) {
  const path = asPath(e.clipboardData?.getData('text') ?? '')
  if (!isPath(path)) return
  e.preventDefault()
  text.value = path
  go(path)
}
function onEnter() {
  const path = asPath(text.value)
  if (isPath(path)) go(/^[a-z]:$/i.test(path) ? `${path}\\` : path)
  else if (path && found.value[0]) go(found.value[0].path)
}

function pick() {
  open.value = false
  emit('picked', list.value!.path)
}
</script>

<template>
  <UModal
    v-model:open="open"
    title="Choose a folder"
    description="Everything inside it is included."
    :ui="{ content: 'max-w-3xl', footer: 'flex-wrap' }"
  >
    <slot />
    <template #body>
      <div v-if="list" class="grid gap-4 sm:grid-cols-[11rem_1fr]">
        <nav aria-label="Places" class="flex gap-1 max-sm:flex-wrap sm:max-h-96 sm:flex-col sm:overflow-y-auto">
          <button
            v-for="p in places"
            :key="p.path"
            type="button"
            class="flex cursor-pointer items-center gap-2 rounded-md px-2 py-2 text-left text-sm hover:bg-accented"
            :class="p.path === list.path ? 'bg-accented font-medium text-highlighted' : 'text-muted'"
            :aria-current="p.path === list.path || undefined"
            :title="p.path"
            @click="go(p.path)"
          >
            <span class="truncate">{{ p.name }}</span>
          </button>
        </nav>

        <div class="flex min-w-0 flex-col gap-3">
          <nav aria-label="Path" class="flex flex-wrap items-center gap-1 text-sm">
            <template v-for="(t, i) in list.trail" :key="t.path">
              <UIcon v-if="i" name="i-lucide-chevron-right" class="size-4 shrink-0 text-dimmed" />
              <button
                v-if="i < list.trail.length - 1"
                type="button"
                class="max-w-48 cursor-pointer truncate rounded px-1 py-1 text-muted underline-offset-4 hover:text-highlighted hover:underline"
                @click="go(t.path)"
              >
                {{ t.name }}
              </button>
              <span v-else class="max-w-64 truncate px-1 py-1 font-medium text-highlighted" aria-current="page" :title="t.path">{{ t.name }}</span>
            </template>
          </nav>

          <UFormField label="Find a folder here, or paste its path" name="find">
            <UInput
              ref="box"
              v-model="text"
              icon="i-lucide-search"
              :loading="!!loading"
              autocomplete="off"
              spellcheck="false"
              class="w-full"
              @paste="onPaste"
              @keydown.enter.prevent="onEnter"
            />
          </UFormField>
          <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>

          <ul ref="rows" class="h-64 overflow-y-auto rounded-lg border border-default">
            <li v-for="f in found" :key="f.path">
              <button
                type="button"
                class="flex w-full cursor-pointer items-center gap-3 px-3 py-2 text-left hover:bg-accented"
                @click="go(f.path)"
              >
                <UIcon name="i-lucide-folder" class="size-4 shrink-0 text-primary" />
                <span class="truncate" :title="f.name">{{ f.name }}</span>
              </button>
            </li>
            <li v-if="!found.length" class="px-3 py-2 text-muted">
              {{ isPath(asPath(text))
                ? 'Press Enter to open this path.'
                : list.folders.length ? 'No folder here has that in its name.' : 'No folders inside this one.' }}
            </li>
          </ul>
        </div>
      </div>
      <p v-else-if="error" role="alert" class="text-sm text-error">{{ error }}</p>
    </template>
    <template #footer>
      <p v-if="list && !isDrives" class="min-w-0 flex-1 basis-full sm:basis-48 text-sm text-muted">
        <span class="block truncate font-medium text-highlighted" :title="list.path">{{ list.trail.at(-1)?.name }}</span>
        {{ list.videos === 1 ? '1 video' : `${list.videos || 'No'} videos` }} directly inside,
        {{ list.folders.length === 1 ? '1 folder' : `${list.folders.length || 'no'} folders` }}
      </p>
      <UButton label="Cancel" color="neutral" variant="ghost" class="ml-auto" @click="open = false" />
      <UButton label="Use this folder" :disabled="!list || isDrives || !!loading" @click="pick" />
    </template>
  </UModal>
</template>
