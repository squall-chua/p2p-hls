export interface Bootstrap { token: string; nodeId: string; name: string; setup?: boolean }
export interface Status { online: boolean; error: string; role: '' | 'member' | 'admin'; canInvite: boolean; oneTimeUse: boolean }
export interface Peer { nodeId: string; displayName: string; online: boolean }
export interface Folders { folders: string[]; canShare: boolean }
export interface FolderEntry { name: string; path: string }
export interface FolderListing {
  path: string
  folders: FolderEntry[]
  trail: FolderEntry[] // from the top of the disk to path
  videos: number // directly in path
  places?: FolderEntry[] // only when asked for ''
}
export interface Member { nodeId: string; displayName: string; role: string; online: boolean; self: boolean }
export interface Members { members: Member[]; pendingInvites: number }
export interface Group { id: string; name: string; current: boolean }
export interface GroupRequest { invite: string; ownerKey: string; groupName: string } // an invite, or the other two
export interface Invite { link: string; code: string }
export interface SetupAnswers extends GroupRequest { displayName: string; sharedFolder: string }
export interface Self { nodeId: string; displayName: string }
export interface CurrentParty { active: boolean; role: string; host: string; contentId: string; title: string; viewers: number }
export interface Party { host: string; hostName: string; contentId: string; title: string; viewers: number }
export interface Update { version: string; ready: boolean; notes: string; watched: boolean }
export interface Approval { nodeId: string; displayName: string; online: boolean }
export interface AccessRequest { nodeId: string; displayName: string; message: string }

// readBootstrap resolves the session token from the injected global (prod) or the
// URL query (dev). Pure + injectable for tests.
export function readBootstrap(win: any, search: string): Bootstrap {
  const g = win?.__P2P__
  if (g?.token) return { token: g.token, nodeId: g.nodeId ?? '', name: g.name ?? '', setup: !!g.setup }
  const t = new URLSearchParams(search).get('token') ?? ''
  return { token: t, nodeId: '', name: '' }
}

// resolveIdentity returns this node's identity from the injected bootstrap when
// it carries a nodeId (prod, same-origin injection), else falls back to
// fetchSelf (GET /api/self) — the dev (`?token=`) path leaves nodeId empty.
export function resolveIdentity(
  boot: Pick<Bootstrap, 'nodeId' | 'name'>,
  fetchSelf: () => Promise<Self>,
): Promise<Self> {
  if (boot.nodeId) return Promise.resolve({ nodeId: boot.nodeId, displayName: boot.name })
  return fetchSelf()
}

let cached: Bootstrap | null = null
function boot(): Bootstrap {
  if (cached) return cached
  cached = readBootstrap(typeof window !== 'undefined' ? window : {}, typeof location !== 'undefined' ? location.search : '')
  return cached
}

let selfPromise: Promise<Self> | null = null

// useBridge returns the typed REST + SSE client, authenticated with the token.
export function useBridge() {
  const { token, nodeId, name, setup } = boot()
  const headers = { Authorization: `Bearer ${token}` }
  const api = <T>(path: string, init?: RequestInit) =>
    fetch(path, { ...init, headers: { ...headers, ...(init?.headers || {}) } }).then(async (r) => {
      const text = await r.text()
      if (!r.ok) throw Object.assign(new Error(`api ${path} ${r.status}`), { status: r.status, body: text.trim() })
      return (text ? JSON.parse(text) : undefined) as T
    })
  const run = () => api<{ run: number }>('/api/run').then((r) => r.run)
  return {
    token, nodeId, name,
    // needsSetup: this is the first run, so only submitSetup and self work.
    needsSetup: !!setup,
    submitSetup: (answers: SetupAnswers) => api<void>('/api/setup', { method: 'POST', body: JSON.stringify(answers) }),
    folders: () => api<Folders>('/api/folders'),
    setFolders: (folders: string[]) => api<void>('/api/folders', { method: 'POST', body: JSON.stringify({ folders }) }),
    browse: (path: string) => api<FolderListing>(`/api/browse?path=${encodeURIComponent(path)}`),
    groups: () => api<Group[]>('/api/groups'),
    joinGroup: (req: GroupRequest) => api<void>('/api/groups/join', { method: 'POST', body: JSON.stringify(req) }),
    switchGroup: (id: string) => api<void>('/api/groups/switch', { method: 'POST', body: JSON.stringify({ id }) }),
    forgetGroup: (id: string) => api<void>('/api/groups/forget', { method: 'POST', body: JSON.stringify({ id }) }),
    update: () => api<Update>('/api/update'),
    installUpdate: () => api<void>('/api/update', { method: 'POST' }),
    quit: () => api<void>('/api/quit', { method: 'POST' }),
    run,
    // untilRestarted resolves once the app has started again after run `before`,
    // or to false if it doesn't within 30 seconds.
    untilRestarted: async (before: number) => {
      for (let i = 0; i < 60; i++) {
        await new Promise((r) => setTimeout(r, 500))
        const now = await run().catch(() => 0)
        if (now && now !== before) return true
      }
      return false
    },
    status: () => api<Status>('/api/status'),
    createInvite: () => api<Invite>('/api/invites', { method: 'POST' }),
    cancelInvites: () => api<void>('/api/invites/cancel', { method: 'POST' }),
    members: () => api<Members>('/api/members'),
    removeMember: (id: string) => api<void>(`/api/members/${id}/remove`, { method: 'POST' }),
    self: () => api<Self>('/api/self'),
    // resolveSelf yields this node's identity, falling back to /api/self in dev
    // (empty bootstrap nodeId) and memoizing so consumers share one fetch.
    resolveSelf: () => (selfPromise ??= resolveIdentity({ nodeId, name }, () => api<Self>('/api/self'))),
    names: () => api<Record<string, string>>('/api/names'), // also of people who are offline
    presence: () => api<Peer[]>('/api/presence'),
    library: () => api<any[]>('/api/library'),
    // prepareTitle has a video that is still pending read next, and waits for its contentId.
    prepareTitle: (pendingId: string) =>
      api<{ contentId: string }>('/api/library/prepare', { method: 'POST', body: JSON.stringify({ pendingId }) }).then((r) => r.contentId),
    catalog: (id: string) => api<any[]>(`/api/peers/${id}/catalog`),
    liveParties: (id: string) => api<{ contentId: string; viewers: number }[]>(`/api/peers/${id}/live-parties`),
    requestAccess: (id: string, message: string) =>
      api<void>(`/api/peers/${id}/request-access`, { method: 'POST', body: JSON.stringify({ message }) }),
    requests: () => api<AccessRequest[]>('/api/requests'),
    approve: (id: string) => api<void>(`/api/requests/${id}/approve`, { method: 'POST' }),
    reject: (id: string) => api<void>(`/api/requests/${id}/reject`, { method: 'POST' }),
    approvals: () => api<Approval[]>('/api/approvals'),
    revoke: (id: string) => api<void>(`/api/approvals/${id}/revoke`, { method: 'POST' }),
    startParty: (contentId: string) => api<{ partyId: string }>('/api/party/start', { method: 'POST', body: JSON.stringify({ contentId }) }),
    joinParty: (hostNodeId: string, contentId: string) => api<void>('/api/party/join', { method: 'POST', body: JSON.stringify({ hostNodeId, contentId }) }),
    leaveParty: () => api<void>('/api/party/leave', { method: 'POST' }),
    endParty: () => api<void>('/api/party/end', { method: 'POST' }),
    audience: () => api<any[]>('/api/party/audience'),
    parties: () => api<Party[]>('/api/parties'), // others' that we may join
    currentParty: () => api<CurrentParty>('/api/party/current'),
    streamURL: (host: string, contentId: string) => `/s/${token}/${host}/${contentId}/playlist.m3u8`,
    thumbURL: (host: string, contentId: string) => `/s/${token}/${host}/${contentId}/thumb.jpg`,
    eventsURL: () => `/api/events?token=${encodeURIComponent(token)}`,
    partyWSURL: () => {
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      return `${proto}://${location.host}/party/${token}`
    },
  }
}
