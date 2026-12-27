# P2P HLS Streaming

![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![WebRTC](https://img.shields.io/badge/transport-WebRTC-333?logo=webrtc)
![HLS](https://img.shields.io/badge/streaming-HLS-orange)
![status](https://img.shields.io/badge/status-prototype-yellow)

A peer-to-peer media application. Each **User** runs a **Node** that shares their local
media **Library**. Other Users discover online **Peers** through a trust-minimized
**signaling server**, browse the Libraries they're allowed to see, and stream (HLS) or
download media **directly peer-to-peer over WebRTC** — the signaling server never sees
catalogs or media bytes. Nodes can also host **Watch Parties**: hard-synced group playback
where the participating Viewers form a **Swarm** that re-serves cached segments to one
another to share distribution load.

Everything is controlled from a local browser UI that the Node serves on loopback.

> **New here?** Start with [CONTEXT.md](CONTEXT.md) — it defines the project's vocabulary
> (Node, Peer, Host, Viewer, Title, Segment, Catalog, Swarm, …). Those capitalized terms are
> used precisely throughout this README and the code.

---

## Install

You need an invite from someone in a group. To start your own group, see
[Deploying the signaling server](#deploying-the-signaling-server).

- **Windows:** download
  [P2P-HLS-Windows.zip](https://github.com/squall-chua/p2p-hls/releases/latest/download/P2P-HLS-Windows.zip),
  extract it, and double-click `P2P-HLS.exe`. ffmpeg is included. The app isn't signed, so Windows
  may warn you: choose *More info*, then *Run anyway*. It opens in its own window;
  closing that quits the app. Minimize it to let others go on watching your videos.
- **macOS and Linux:** download an archive from the
  [latest release](https://github.com/squall-chua/p2p-hls/releases/latest), extract it, and run
  `p2p-hls`. Install `ffmpeg` to share your own videos; you can watch without it.

The app asks for your invite code and your name. On macOS and Linux it opens in your browser.

## Table of contents

- [Install](#install)
- [How it works](#how-it-works)
- [Repository layout](#repository-layout)
- [Prerequisites](#prerequisites)
- [Getting started](#getting-started)
  - [1. Build](#1-build)
  - [2. Start the signaling server](#2-start-the-signaling-server)
  - [3. Configure and run a Node](#3-configure-and-run-a-node)
  - [4. Run a second Node and connect them](#4-run-a-second-node-and-connect-them)
- [Configuration](#configuration)
- [Deploying the signaling server](#deploying-the-signaling-server)
- [Using the app](#using-the-app)
- [The control-plane API](#the-control-plane-api)
- [Development](#development)
- [Design decisions](#design-decisions)
- [Troubleshooting](#troubleshooting)
- [License](#license)

---

## How it works

There are exactly **two binaries**:

| Binary | Package | Role |
| --- | --- | --- |
| `signal-server` | [`cmd/signal-server`](cmd/signal-server) | Shared, stateless **signaling server**. Brokers WebRTC handshakes and tracks **Presence** (who's online). Sees no catalogs and no media. One per network/group. |
| `node` | [`cmd/node`](cmd/node) | The app a **User** runs. Holds the identity keypair + Library, talks P2P to Peers, and serves a local browser UI. One per User. |

A Node does three things at once:

1. **Connects to the signaling server** to learn Presence and to negotiate direct
   WebRTC connections to Peers (a STUN server is used for NAT traversal).
2. **Serves its own Library** — scans configured shared folders into a Catalog, enforces an
   access policy (public / restricted + allow / block lists), and streams Titles to permitted
   Viewers as HLS over the WebRTC data channel.
3. **Serves a loopback control plane** — an embedded Nuxt single-page app plus a REST + SSE
   bridge (bound to `127.0.0.1` by default) that the User drives from their browser.

The feature set was built in vertical slices, each backed by an ADR (see
[Design decisions](#design-decisions)):

- **Foundation** — identity, signaling, peer sessions, the peer wire protocol.
- **Library & browse** — Catalog, access policy, request-access flow.
- **HLS streaming** — `ffmpeg`-backed segmenting, on-the-fly subtitle conversion.
- **Watch Party sync** — host-authoritative play/pause/seek, Viewers follow.
- **Mesh Swarm** — Viewers re-serve verified, cached Segments to each other (BLAKE3 integrity).
- **Browser UI control plane** — the Nuxt SPA + REST/SSE bridge.
- **Watch Party Danmaku** — ephemeral, Host-relayed scrolling comments (emoji-aware), rate-limited per sender.

---

## Repository layout

```
cmd/
  node/             # the Node binary (User-facing app)
  signal-server/    # the signaling server binary
internal/
  app/              # Node wiring, config, party coordinator, swarm session (the I/O shell)
  signaling/        # signaling client
  signalserver/     # signaling server implementation
  peer/             # WebRTC peer sessions + peer wire protocol (control + bulk channels)
  identity/         # Ed25519 keypair, Node ID, signed-SDP identity binding
  library/          # shared-folder scanner, ffprobe metadata, SQLite store
  catalog/          # access-filtered listing + access policy + access requests
  media/            # HLS engine (ffmpeg segmenting, subtitle conversion), media service
  party/            # pure Watch Party sync engine (host + viewer, deterministic)
  swarm/            # pure mesh decision engine (peer-have, RTT-aware source selection)
  bridge/           # loopback HTTP server: REST + SSE + HLS proxy + embedded SPA
  proc/             # hides console windows of child processes on Windows
  buildcheck/       # build-time assertions
proto/peer/v1/      # protobuf wire types for the peer protocol
webui/              # Nuxt 4 single-page app (the browser UI) + Vitest + Playwright
worker/             # signaling server for Cloudflare (Worker + Durable Object, TypeScript)
deploy/             # signaling server: Docker Compose (Caddy + optional TURN), systemd unit
  windows/          # builds the Windows download (app + ffmpeg)
docs/
  adr/              # Architecture Decision Records (0001–0008)
  superpowers/      # design specs + per-slice implementation plans
test/               # cross-package end-to-end tests (boot real nodes + signaling)
CONTEXT.md          # domain glossary — read this first
```

---

## Prerequisites

| Tool | Version | Needed for | Notes |
| --- | --- | --- | --- |
| **Go** | 1.26.12+ | building/running both binaries, tests | Pure-Go SQLite (`modernc.org/sqlite`) — **no CGO/C compiler required**. |
| **ffmpeg** + **ffprobe** | recent | indexing & streaming media | Must be on `PATH`. `ffprobe` reads metadata; `ffmpeg` segments to HLS and converts subtitles. |
| **Node.js** + **npm** | Node 22+ | building the browser UI | Only needed to build/develop the SPA. `npm ci` needs network access. |
| `protoc` + `protoc-gen-go` | any | regenerating protobuf | Only if you edit `proto/peer/v1/peer.proto`. |

The Go binaries embed the SPA at compile time, so **a finished `node` binary needs only Go +
ffmpeg/ffprobe at runtime** — Node.js is a build-time dependency, not a runtime one.

---

## Getting started

This walkthrough runs everything locally: one signaling server and two Nodes (a **Host** that
shares a video and a **Viewer** that watches it) on the same machine.

### 1. Build

The browser UI is embedded into the `node` binary, so the *complete* build is two steps:
build the SPA, then build the Go binaries. The `Makefile` does both:

```bash
make build      # runs `make webui` (npm ci + nuxt generate) then builds bin/node and bin/signal-server
```

This produces `bin/node` and `bin/signal-server`.

> **Go-only build (faster, no Node.js, placeholder UI).** The repo commits a placeholder
> `internal/bridge/dist/index.html`, so the Go code compiles without ever running the SPA build:
> ```bash
> go build -o bin/node ./cmd/node
> go build -o bin/signal-server ./cmd/signal-server
> ```
> The binary works for P2P/streaming, CLI, and tests, but the browser UI is a placeholder until
> you run `make webui`. Use `make build` whenever you want the real UI.

### 2. Start the signaling server

In its own terminal:

```bash
./bin/signal-server -addr :8080
# or, without building:  go run ./cmd/signal-server -addr :8080
```

It listens on `ws://<addr>/ws` (here `ws://localhost:8080/ws`). Leave it running — both Nodes
connect to it. Flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `-addr` | `:8080` | TCP listen address. |
| `-max-clients` | `1000` | Maximum open connections. |
| `-tls-cert`, `-tls-key` | – | Serve TLS directly instead of behind a proxy. |
| `-version` | – | Print the version and exit. |

Set the `SIGNAL_TOKEN` environment variable to require an access token. `GET /healthz` answers `ok`.

### 3. Configure and run a Node

Without a `config.toml`, a Node opens a welcome screen that asks for an invite (or the owner key), a name
and an optional folder to share, and writes the file for you. Here we write it by hand.

Give each Node its own **config directory** (holds its identity key, config, library DB, and
segment cache). Create one for the Host and drop a sample movie into a shared folder:

```bash
mkdir -p ./host/media
cp /path/to/some-movie.mp4 ./host/media/        # .mp4 .mkv .mov .m4v .webm are indexed
```

Create `./host/config.toml`:

```toml
display_name       = "host"
signaling_url      = "ws://localhost:8080/ws"
shared_folders     = ["./host/media"]
default_visibility = "public"        # "public" = anyone may browse; "restricted" = request access
stun_servers       = ["stun:stun.l.google.com:19302"]
# allow_list = ["<node-id>"]         # always-allowed peers (restricted mode)
# block_list = ["<node-id>"]         # always-denied peers
# data_dir   = "./host"              # where library.db + cache/ live (default: the config dir)
```

Run the Host Node:

```bash
./bin/node --name host --config-dir ./host
```

On start it prints the **Node ID** — a lowercase, unpadded base32 string derived from the
Node's public key (share this with Viewers) — opens the browser UI, and indexes the shared
folders in the background. Your own videos are listed at once; each can be watched, and is
visible to others, once it has been read:

```
Node ID: <base32-node-id>
Library: indexing [/path/to/host/media] in the background
UI ready: http://127.0.0.1:53124
```

`node` flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--name` | `display_name` from the config | Display name shown to Peers. |
| `--config-dir` | OS config dir (`~/.config/p2p-hls`, etc.) | Base dir for `identity.key`, `config.toml`, `library.db`, `cache/`. |
| `--bridge-addr` | `127.0.0.1:0` | Loopback bind address for the UI (`:0` = random free port). |
| `--no-open` | `false` | Don't auto-open a browser (useful for headless/servers). |
| `--version` | – | Print the version and exit. |

### 4. Run a second Node and connect them

In another terminal, create `./viewer/config.toml` (a Viewer needs no shared folders):

```toml
display_name  = "viewer"
signaling_url = "ws://localhost:8080/ws"
```

```bash
./bin/node --name viewer --config-dir ./viewer
```

Both Nodes register with the same signaling server, so each sees the other in **Presence**.
From the Viewer's browser UI you can now browse the Host, stream the movie, and start/join a
Watch Party — see below.

> A Node that can't reach the signaling server still starts. It shows as offline and connects by
> itself once the server is back.

---

## Configuration

A Node reads `config.toml` from its `--config-dir`. A missing file is fine — pure defaults are
used. All keys:

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `display_name` | string | `"anonymous"` | Name shown to Peers (the `--name` flag overrides it). |
| `signaling_url` | string | `ws://localhost:8080/ws` | WebSocket URL of the signaling server. Must be `wss://` unless it is on this machine. |
| `signaling_token` | string | `""` | Access token, if the signaling server requires one. |
| `allow_insecure_signaling` | bool | `false` | Permit `ws://` to another machine. Only for a trusted LAN. |
| `stun_servers` | []string | `["stun:stun.l.google.com:19302"]` | STUN servers for WebRTC NAT traversal. |
| `[[groups]]` | tables | none | The groups you have joined (`name`, `signaling_url`, `signaling_token`). The app keeps this; `signaling_url` above says which is current. |
| `[[turn_servers]]` | tables | none | TURN relays (`url`, `username`, `credential`) for networks where a direct connection is impossible. |
| `shared_folders` | []string | `[]` | Directories scanned into the Library. Indexed extensions: `.mp4 .mkv .mov .m4v .webm`. |
| `default_visibility` | string | `"restricted"` | `"public"` (anyone may browse) or `"restricted"` (Viewers must request access). |
| `allow_list` | []string | `[]` | Node IDs always allowed (restricted mode). |
| `block_list` | []string | `[]` | Node IDs always denied. |
| `data_dir` | string | the config dir | Where `library.db` and `cache/` are stored. |
| `cache_max_gb` | number | `2` | Size limit for cached HLS renditions. Idle ones are also dropped after 6 hours. A title watched in the last 30 minutes is never evicted, so usage can exceed the limit. |
| `check_updates` | bool | `true` | Ask GitHub for a newer version after starting and once a day, and on Windows download it. |

```toml
[[turn_servers]]
url        = "turn:turn.example.com:3478"
username   = "p2p"
credential = "..."
```

> **Note:** Subfolders are scanned recursively. Library items are identified by a
> hash (BLAKE3) of their size and contents, so identical files in different folders collapse to a
> single library entry — copying a video into a subfolder does not create a second
> entry.
>
> The hash covers samples of a large file, not every byte, so a video is ready in well under a
> second whatever its size ([ADR 0009](docs/adr/0009-content-id-from-samples.md)). The newest
> files go first, and pressing a video that isn't ready yet makes it the next one. Hashes are
> remembered, so unchanged files aren't read again. Posters follow once every video is ready.

**Files created under the config/data dir:**

```
<config-dir>/identity.key     # Ed25519 keypair (this Node's stable identity) — keep private
<config-dir>/config.toml       # the file above
<data-dir>/library.db          # SQLite index of shared Titles + approved Peers
<data-dir>/cache/              # cached HLS segments
```

---

## Deploying the signaling server

Only the signaling server needs hosting; each User runs their own Node. Either let Cloudflare run
it, or host it yourself. Both work with the same app, but only the Cloudflare one has a member
list and one-time invites; the self-hosted one uses a single link for the whole group.

### On Cloudflare

[`worker/`](worker) is the signaling server as a Cloudflare Worker with one Durable Object. It
needs no server or domain name, and a small group should fit the free plan. You need a Cloudflare account and
Node.js 22.19+.

```bash
cd worker
npm ci
npx wrangler login
openssl rand -hex 24                          # your owner key; keep it private
npx wrangler secret put SIGNALING_TOKEN       # paste it; answer yes to creating the Worker
npx wrangler deploy                           # prints https://p2p-hls-signaling.<you>.workers.dev
```

If the deploy fails with code 10063, the account has no `workers.dev` subdomain yet: open *Workers*
in the Cloudflare dashboard once to create it, then deploy again.

The released app has its own server built in. To make it use yours, set the environment variable
`P2P_HLS_SERVER=https://p2p-hls-signaling.<you>.workers.dev` before starting it. Your guests don't
need to: your invite links name your server.

Now open the app, choose **Start a new group**, and enter a name and the owner key. You are the
group's admin. The key isn't saved; keep it to yourself, since whoever has it can start groups and
become an admin of any group they know the address of.

To let someone in, use the empty **Invite** seat. Send them the link, which opens a page that
explains how to get the app, or just the code if they have it already. Each invite lets one person
join and stops working after 7 days. The server then remembers that Node, so a second computer needs
its own invite. Admins see everyone on the **People** page and can remove people there. Someone who
was removed can come back with a new invite, from the group menu.

One server can hold many groups, which can't see each other. The menu next to the logo switches
between the ones you have joined; you are online in one at a time.

If the owner key leaks, set a new `SIGNALING_TOKEN` and remove anyone you don't recognise. There is no TURN relay, so a few pairs of Users
behind strict networks may be unable to connect to each other.

### On your own server

You need a machine with a public IP and a domain name pointing at it.

```bash
cd deploy
cp .env.example .env      # set DOMAIN and SIGNAL_TOKEN
docker compose up -d      # add "--profile turn" to also run a TURN relay
```

Caddy obtains the TLS certificate. The invite link to paste into the app is
`https://signal.example.com/join#<SIGNAL_TOKEN>` (this server has no page there for browsers). Or
set, in each User's `config.toml`:

```toml
signaling_url   = "wss://signal.example.com/ws"
signaling_token = "<SIGNAL_TOKEN>"
```

Without `SIGNAL_TOKEN`, anyone who finds the server can register and see who is online. For
`--profile turn`, set `TURN_PASSWORD`, open UDP/TCP 3478 and UDP 49152–65535, and give Users the
matching `[[turn_servers]]` entry. The server's public address is detected; set
`TURN_EXTERNAL_IP` if that picks the wrong one. A TURN relay carries the media itself (still encrypted), so it
uses real bandwidth. To run without Docker, see
[`deploy/signal-server.service`](deploy/signal-server.service).

The server limits total connections and per-connection message size and rate, but not connections
per IP address; add that in your proxy or firewall if the server is public.

The Windows app updates itself: it downloads a newer release in the background and installs it
when the User presses **Restart to update**, or the next time it starts. If the new version
doesn't open, the old one comes back. Other systems only get a notice with a link. Updates are
signed, and the app installs nothing else, so run `deploy/update-key.sh` once before the first
release, commit `internal/update/release.pub`, and keep a backup of the key.

Pushing a `v*` tag builds the downloads for Windows, macOS and Linux plus a signaling server
image ([.github/workflows/release.yml](.github/workflows/release.yml)). All Nodes in a group must
run the same protocol version, so upgrade them and the server together.

---

## Using the app

From a Node's browser UI:

1. **Presence** — the *Watch* page shows a lit seat for each Peer who is online. The empty seat
   invites someone new.
2. **Browse a Peer** — open a Peer to request its **Catalog**. If the Host is `public`, you see
   its Titles immediately; if `restricted`, you **request access** and the Host approves you from
   their *People* page. Approvals are remembered across restarts and can be withdrawn there. While you're browsing a Peer, the page polls the Host's
   live Watch Parties, so a **Join** button appears on a Title as soon as the Host starts a party
   on it — no manual refresh. The main page lists every live party you can join under
   **Watching now**, and a notice appears on the other pages when one starts.
3. **Stream a Title** — pick a Title to play it as HLS, pulled directly from the Host over
   WebRTC. Text subtitle tracks are converted to WebVTT on the fly (image-based subtitle
   tracks aren't rendered yet).
4. **Watch Party** — a Host **starts a party** on a Title; Viewers **join** it. The Host's
   playback (play / pause / seek) is authoritative and all Viewers stay hard-synced, and Viewers
   see the Host's playback **progress** in real time. While a party is live, Viewers form a
   **Swarm**: each caches Segments and re-serves them to other Viewers (integrity-checked against
   Host-published BLAKE3 hashes), offloading the Host.
5. **Danmaku** — during a party, Viewers fire ephemeral **Danmaku**: scrolling on-screen comments
   with emoji (type `:shortcode:` for typeahead). The Host relays each comment to everyone,
   length-capped on grapheme boundaries and rate-limited per sender. Danmaku is never persisted.

Choose what you share under **My folders**; changing it restarts the Node in place. The power button
at the top right quits the app.

The UI updates live via Server-Sent Events (Presence changes, access requests, audience changes,
party-ended, …).

---

## The control-plane API

The Node's loopback bridge exposes a small REST + SSE API (token-guarded; the served page injects
the token same-origin so it stays out of browser history). It backs the SPA, but is also handy
for scripting/automation.

| Method & path | Purpose |
| --- | --- |
| `GET /api/self` | This Node's ID and display name. |
| `GET /api/status` | Whether the Node is connected to signaling and, if not, why. |
| `POST /api/invites`, `POST /api/invites/cancel` | Create an invite (`link`, and `code` if that is enough); make all unused ones stop working. |
| `GET /api/members`, `POST /api/members/{id}/remove` | Admins: list the group's members; remove one. |
| `POST /api/setup` | First run only: check an invite and write `config.toml`. |
| `GET /api/folders`, `POST /api/folders` | The shared folders; replace them, which restarts the Node. |
| `GET /api/groups` | The groups you have joined. |
| `POST /api/groups/join` | Join with `{"invite": "..."}`, or start one with `{"ownerKey": "...", "groupName": "..."}`. Restarts the Node. |
| `POST /api/groups/switch`, `POST /api/groups/forget` | Move to another group (restarts the Node); drop one from the list (`{"id": "..."}`). |
| `GET /api/browse?path=` | List folders on this computer, for choosing one to share. |
| `GET /api/run` | Changes each time the Node restarts. |
| `POST /api/show` | Bring the UI to the front. |
| `GET /api/update`, `POST /api/update` | A newer version, if there is one; restart into it once it is downloaded (Windows). |
| `POST /api/quit` | Stop the program. |
| `GET /api/presence` | Online Peers. |
| `GET /api/names` | The last known name of everyone seen so far, by Node ID. |
| `GET /api/library` | This Node's own shared Titles. Those not read yet have a `pendingId` instead of a `contentId`. |
| `POST /api/library/prepare` | Read a pending Title next (`{"pendingId": "..."}`); answers with its `contentId` when done. |
| `GET /api/peers/{id}/catalog` | A Peer's access-filtered Catalog. |
| `GET /api/peers/{id}/live-parties` | A Peer's currently-live Watch Parties (Title + Viewer count) — the lightweight poll behind the auto-appearing **Join**. |
| `POST /api/peers/{id}/request-access` | Ask a Host for access (`{"message": "..."}`). |
| `GET /api/requests` | Pending inbound access requests. |
| `POST /api/requests/{id}/approve` | Approve a pending request. |
| `POST /api/requests/{id}/reject` | Reject a pending request. |
| `GET /api/approvals` | Peers approved from the UI. |
| `POST /api/approvals/{id}/revoke` | Withdraw an approval. |
| `GET /api/parties` | The live Watch Parties of everyone online who lets this Node see their Library. Kept up to date while the UI is open. |
| `GET /api/party/current` | The party this Node is hosting or viewing, if any. |
| `GET /api/party/audience` | Current Audience. |
| `POST /api/party/start` | Start a Watch Party (`{"contentId": "..."}`). |
| `POST /api/party/join` | Join a party (`{"hostNodeId": "...", "contentId": "..."}`). |
| `POST /api/party/leave` | Leave the party being viewed. |
| `POST /api/party/end` | End the party being hosted. |
| `GET /api/events` | Server-Sent Events stream of live updates. |
| `GET /s/{token}/{host}/{contentId}/{name}` | HLS playlists/segments proxied from a Host. |
| `GET /party/{token}` | Player ↔ sync-engine WebSocket (used by the SPA); also carries Danmaku in both directions. |

---

## Development

```bash
make test          # go test ./...
go test -race ./... # the CI gate (race detector on)
go vet ./...
gofmt -l .         # must print nothing (CI fails on unformatted files)
```

Web UI:

```bash
make webui         # npm ci + nuxt generate, then copy the SPA into internal/bridge/dist for embedding
make webui-test    # vitest (unit tests for the SPA)
make webui-e2e     # Playwright smoke test (boots a signal server + 2 real Nodes)

cd webui && npm run dev   # live-reloading dev server; open the Node's printed "Dev URL (nuxt dev)"
```

> `make webui` overwrites `internal/bridge/dist/`. Everything there except `index.html` is
> gitignored; restore the committed placeholder before committing Go-only changes:
> `git restore internal/bridge/dist/index.html`.

Protobuf (only when `proto/peer/v1/peer.proto` changes):

```bash
make proto         # protoc --go_out=. ... proto/peer/v1/peer.proto
make tidy          # go mod tidy
```

The Windows download (needs `curl`, `unzip` and `zip`):

```bash
make webui && deploy/windows/package.sh v0.0.0-dev out    # out/P2P-HLS-Windows.zip
```

**CI** ([.github/workflows/ci.yml](.github/workflows/ci.yml)) runs two jobs on push/PR: a Go job
(`gofmt` check, `go vet`, `go test -race ./...`, `govulncheck`) and a Web UI job (`npm ci`, `vitest`, `nuxt
generate`). The Playwright e2e boots two real Nodes.

---

## Design decisions

Architecture Decision Records live in [`docs/adr/`](docs/adr):

| ADR | Decision |
| --- | --- |
| [0001](docs/adr/0001-peer-wire-protocol.md) | Peer wire protocol (control + bulk channels). |
| [0002](docs/adr/0002-content-id-full-blake3-hash.md) | Content ID = full BLAKE3 hash of the source file (superseded by 0009). |
| [0003](docs/adr/0003-identity-binding-signed-sdp.md) | Identity binding via signed SDP. |
| [0004](docs/adr/0004-watch-party-sync-model.md) | Host-authoritative Watch Party sync model. |
| [0005](docs/adr/0005-mesh-swarm-distribution.md) | Mesh Swarm Segment distribution. |
| [0006](docs/adr/0006-browser-ui-control-plane.md) | Browser-UI control plane. |
| [0007](docs/adr/0007-watch-party-danmaku.md) | Watch Party Danmaku: ephemeral, Host-relayed. |
| [0008](docs/adr/0008-group-membership-one-time-invites.md) | Group membership and one-time invites. |
| [0009](docs/adr/0009-content-id-from-samples.md) | Content ID = BLAKE3 hash of the size and 16 samples of the source file. |

Per-slice design specs and implementation plans are under
[`docs/superpowers/`](docs/superpowers).

---

## Troubleshooting

- **Node exits immediately / "failed to dial signaling".** The signaling server isn't reachable
  at `signaling_url`. Start `signal-server` first and check the URL/port.
- **Library indexes 0 titles.** Confirm `ffprobe` is on `PATH`, the `shared_folders` paths exist,
  and the files use an indexed extension (`.mp4 .mkv .mov .m4v .webm`).
- **A Peer can't browse my Library.** With `default_visibility = "restricted"` they must request
  access and you must approve them (or add their Node ID to `allow_list`).
- **The browser UI is blank/placeholder.** You built Go-only. Run `make webui` (or `make build`)
  to embed the real SPA.
- **Two Nodes don't see each other.** They must use the *same* `signaling_url` and *different*
  `--config-dir`s (otherwise they share one identity).
- **A Peer is online but can't be reached, or Swarm offload doesn't kick in.** Some networks
  (symmetric NAT, strict firewalls) block direct connections. Configure a TURN relay with
  `[[turn_servers]]`. Without one, Swarm edges silently fall back to fetching from the Host.
- **The Windows app shows no window.** Click its icon next to the clock, sometimes behind the `^` arrow.
  Without Microsoft's WebView2, which comes with Windows 11, it opens in the browser instead. Its log is `%AppData%\p2p-hls\log.txt`.
- **"signal timestamp is off".** The two machines' clocks differ by more than 5 minutes.
- **"incompatible version" in the log.** The two Nodes run different releases; upgrade both.
