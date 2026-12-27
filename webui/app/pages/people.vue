<script setup lang="ts">
import { useAction } from '~/composables/useAction'
import { useBridge, type AccessRequest, type Approval, type Members } from '~/composables/useBridge'
import { useGroup } from '~/composables/useGroup'
import { useLiveData } from '~/composables/useLiveData'

const bridge = useBridge()
const { peers, status } = useGroup()
const requests = ref<AccessRequest[]>([])
const approvals = ref<Approval[]>([])
const members = ref<Members | null>(null) // admins only

async function load() {
  // First, because the app learns the names of people who are offline from it.
  members.value = (await bridge.status()).role === 'admin' ? await bridge.members().catch(() => members.value) : null
  ;[requests.value, approvals.value] = await Promise.all([bridge.requests(), bridge.approvals()])
}
const { busy, run } = useAction(load)

const live = useLiveData((kind) => { if (kind === 'requests' || kind === 'presence') load() })
onMounted(() => { live.start(); load() })
onBeforeUnmount(live.stop)
</script>

<template>
  <div class="max-w-3xl space-y-8">
    <h1 class="text-3xl font-bold text-highlighted">People</h1>

    <section v-if="requests.length">
      <h2 class="text-xl font-bold text-highlighted">Asking to see your videos</h2>
      <ul class="mt-2 divide-y divide-default">
        <PersonRow
          v-for="r in requests"
          :key="r.nodeId"
          :node-id="r.nodeId"
          :name="r.displayName"
          :online="peers.some((p) => p.nodeId === r.nodeId)"
          :note="r.message && `“${r.message}”`"
        >
          <UButton
            label="Decline"
            color="neutral"
            variant="ghost"
            size="sm"
            :disabled="!!busy"
            @click="run(r.nodeId, () => bridge.reject(r.nodeId), 'Request declined')"
          />
          <UButton
            label="Allow"
            size="sm"
            :loading="busy === r.nodeId"
            @click="run(r.nodeId, () => bridge.approve(r.nodeId), `${r.displayName || 'They'} can now see your videos`)"
          />
        </PersonRow>
      </ul>
    </section>

    <section>
      <h2 class="text-xl font-bold text-highlighted">Can see your videos</h2>
      <ul v-if="approvals.length" class="mt-2 divide-y divide-default">
        <PersonRow v-for="a in approvals" :key="a.nodeId" :node-id="a.nodeId" :name="a.displayName" :online="a.online">
          <ConfirmButton
            label="Stop sharing"
            confirm="Stop sharing now"
            :of="a.displayName"
            :loading="busy === a.nodeId"
            @confirmed="run(a.nodeId, () => bridge.revoke(a.nodeId), 'They can no longer see your videos')"
          />
        </PersonRow>
      </ul>
      <p v-else class="mt-2 text-muted">
        Nobody you've allowed yet. When someone asks, you'll see it here.
      </p>
    </section>

    <section v-if="members">
      <h2 class="text-xl font-bold text-highlighted">Everyone in the group</h2>
      <p class="mt-1 text-muted">You're an admin, so you can invite and remove people.</p>
      <ul class="mt-2 divide-y divide-default">
        <PersonRow v-for="m in members.members" :key="m.nodeId" :node-id="m.nodeId" :name="m.displayName" :online="m.online">
          <template #badge>
            <UBadge v-if="m.role === 'admin'" color="neutral" variant="outline" size="sm">Admin</UBadge>
            <span v-if="m.self" class="text-sm font-normal text-muted">You</span>
          </template>
          <ConfirmButton
            v-if="!m.self"
            label="Remove"
            confirm="Remove now"
            :of="m.displayName"
            :loading="busy === m.nodeId"
            @confirmed="run(m.nodeId, () => bridge.removeMember(m.nodeId), `${m.displayName} was removed`)"
          />
        </PersonRow>
      </ul>
      <p v-if="members.pendingInvites" class="mt-4 flex flex-wrap items-center gap-x-3 text-muted">
        {{ members.pendingInvites }} unused {{ members.pendingInvites === 1 ? 'invite' : 'invites' }}
        <UButton
          label="Cancel all"
          color="neutral"
          variant="link"
          size="sm"
          :loading="busy === 'invites'"
          @click="run('invites', bridge.cancelInvites, 'Unused invites no longer work')"
        />
      </p>
    </section>

    <p v-else-if="status?.role === 'member'" class="text-muted">Admins of this group can invite and remove people.</p>
  </div>
</template>
