import { useBridge, type Group, type Party, type Peer, type Status } from './useBridge'
import { useLiveData } from './useLiveData'

// useGroup shares one live view of who is here, so the pages and the layout don't
// each poll for it. The layout calls start/stop.
export function useGroup() {
  const bridge = useBridge()
  const peers = useState<Peer[]>('peers', () => [])
  const names = useState<Record<string, string>>('names', () => ({}))
  const status = useState<Status | null>('status', () => null) // null until first loaded
  const requestCount = useState('requestCount', () => 0)
  const parties = useState<Party[]>('parties', () => []) // others' that we may join
  const groups = useState<Group[]>('groups', () => [])

  async function refresh() {
    [peers.value, status.value, names.value] = await Promise.all([bridge.presence(), bridge.status(), bridge.names()])
  }
  async function refreshRequests() {
    requestCount.value = (await bridge.requests()).length
  }
  async function refreshParties() {
    parties.value = await bridge.parties()
  }
  async function refreshGroups() {
    groups.value = await bridge.groups()
  }
  const live = useLiveData((kind) => {
    if (kind === 'presence') refresh()
    if (kind === 'requests') refreshRequests()
    if (kind === 'parties') refreshParties()
  })
  async function start() {
    live.start()
    await Promise.all([refresh(), refreshRequests(), refreshParties(), refreshGroups()])
  }
  const nameOf = (id: string) => peers.value.find((p) => p.nodeId === id)?.displayName || names.value[id] || ''
  return { peers, status, requestCount, parties, groups, refreshGroups, nameOf, start, stop: live.stop }
}
