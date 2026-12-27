// The signaling server as a Durable Object: tracks who is online and relays
// opaque messages, as internal/signalserver does; the Go tests there run against
// both (make worker-test). Unlike that one it knows its members: a Node gets in if
// it is one, or by using up an invite, or with the owner key (ADR 0008).
//
// The object is evicted from memory whenever it is idle, while its connections
// stay open. So anything that must outlive a single event is kept in the socket's
// attachment, never in a field.
import { DurableObject } from "cloudflare:workers";
import type { Env } from "./index.ts";
import { Members, type Role } from "./members.ts";

const MAX_MESSAGE = 64 * 1024; // a relayed SDP is a few KB
const MAX_DISPLAY_NAME = 64; // code points
const RELAYS_PER_SECOND = 20;
const RELAY_BURST = 100;
const CLOSE_SUPERSEDED = 4001; // signaling.CloseSuperseded
const CLOSE_REMOVED = 4003; // signaling.CloseRemoved
const MAX_PENDING = 100; // connections that have not registered
const MAX_PENDING_PER_IP = 5;

// Must equal signaling.Ping byte for byte. Cloudflare answers it by itself,
// without waking the object, and remembers when it last did.
const PING = '{"type":"ping"}';
const PONG = '{"type":"pong"}';

interface Peer {
  node_id: string;
  public_key: string; // base64, as in the JSON
  display_name: string;
}

// Attachment is what we know about a connection. A dropped one has null.
interface Attachment {
  since: number;
  ip?: string; // until registered
  code?: string; // SHA-256 of the owner key or invite it presented, if any
  nonce?: string; // base64; set until the client answers the challenge
  peer?: Peer; // set once registered
}

export class Room extends DurableObject<Env> {
  protected maxClients = 1000; // open connections, registered or not
  protected handshakeTimeout = 10_000;
  protected open = false; // tests only: let anyone in
  protected silenceTimeout = 90_000; // clients ping every 25 s
  protected sweepInterval = 5 * 60_000;

  // Losing this to eviction is harmless: 10 idle seconds refill the bucket anyway.
  private buckets = new WeakMap<WebSocket, { tokens: number; at: number }>();

  protected members: Members;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.members = new Members(ctx.storage.sql);
    ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair(PING, PONG));
  }

  async fetch(request: Request): Promise<Response> {
    if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket") {
      return new Response("expected a WebSocket\n", { status: 426 });
    }
    if ((await this.ctx.storage.getAlarm()) === null) {
      await this.ctx.storage.setAlarm(Date.now() + this.sweepInterval);
    }
    this.members.prepare();
    const token = request.headers.get("Authorization")?.replace(/^Bearer /, "");
    const code = token ? await sha256(token) : undefined;
    const ip = request.headers.get("CF-Connecting-IP") ?? "";

    // Anyone can get this far, so strangers must not use up the members' places.
    this.sweep();
    const all = this.connections();
    const pending = all.filter(({ conn }) => !conn.peer);
    if (pending.filter(({ conn }) => conn.ip === ip).length >= MAX_PENDING_PER_IP) {
      return new Response("too many connections\n", { status: 429 });
    }
    if (all.length >= this.maxClients || pending.length >= MAX_PENDING) {
      return new Response("server full\n", { status: 503 });
    }

    const { 0: client, 1: server } = new WebSocketPair();
    const nonce = toBase64(crypto.getRandomValues(new Uint8Array(32)));
    this.ctx.acceptWebSocket(server);
    attach(server, { since: Date.now(), nonce, ip, code });
    send(server, "challenge", { nonce });
    return new Response(null, { status: 101, webSocket: client });
  }

  async webSocketMessage(ws: WebSocket, raw: string | ArrayBuffer): Promise<void> {
    const conn = attachment(ws);
    if (!conn) return; // already dropped
    if ((typeof raw === "string" ? raw.length : raw.byteLength) > MAX_MESSAGE) {
      return this.drop(ws, 1009, "message too large");
    }
    if (!this.allow(ws)) return this.drop(ws, 1008, "too many messages");

    const msg = parse(raw);
    if (conn.peer) {
      if (msg?.type === "relay") this.relay(conn.peer.node_id, msg.data);
      if (msg?.type === "admin_request") await this.admin(ws, conn.peer.node_id, msg.data);
      return;
    }
    if (!conn.nonce) return; // still verifying its register message
    if (msg?.type !== "register") return this.reject(ws, "expected register");

    // A nonce is good for one attempt. Verifying yields to other events, so clear
    // it first.
    attach(ws, { since: conn.since, ip: conn.ip });
    const peer = await verifyRegister(msg.data, conn.nonce);
    const ownerKey = await sha256(this.env.SIGNALING_TOKEN);
    if (!attachment(ws)) return; // dropped or closed meanwhile
    if (!peer) return this.reject(ws, "invalid registration");
    const role = this.members.admit(peer, conn.code, ownerKey) ?? (this.open ? "member" : null);
    if (!role) return this.reject(ws, "not a member of this group", "not_member");
    this.register(ws, peer, role);
  }

  async webSocketClose(ws: WebSocket): Promise<void> {
    this.drop(ws, 1000, "");
  }

  async webSocketError(ws: WebSocket): Promise<void> {
    this.drop(ws, 1011, "");
  }

  // The alarm clears out clients that vanished without closing, such as a laptop
  // that went to sleep, even if nobody else connects.
  async alarm(): Promise<void> {
    this.sweep();
    if (this.connections().length > 0) await this.ctx.storage.setAlarm(Date.now() + this.sweepInterval);
    // Anyone can connect to a made-up group. Don't keep a trace of those.
    else if (this.members.list().length === 0) await this.ctx.storage.deleteAll();
  }

  private sweep(): void {
    const now = Date.now();
    for (const { ws, conn } of this.connections()) {
      const seen = Math.max(conn.since, this.ctx.getWebSocketAutoResponseTimestamp(ws)?.getTime() ?? 0);
      if (now - seen > (conn.peer ? this.silenceTimeout : this.handshakeTimeout)) this.drop(ws, 1001, "timed out");
    }
  }

  private connections(): { ws: WebSocket; conn: Attachment }[] {
    return this.ctx.getWebSockets().flatMap((ws) => {
      const conn = attachment(ws);
      return conn && ws.readyState === WebSocket.OPEN ? [{ ws, conn }] : [];
    });
  }

  private register(ws: WebSocket, peer: Peer, role: Role): void {
    const others: Peer[] = [];
    for (const { ws: other, conn } of this.connections()) {
      if (conn.peer?.node_id === peer.node_id) {
        // The newer connection wins. Peers see a join, not a leave.
        attach(other, null);
        close(other, CLOSE_SUPERSEDED, "superseded");
      } else if (conn.peer) {
        others.push(conn.peer);
      }
    }
    attach(ws, { since: Date.now(), peer });
    send(ws, "presence_snapshot", { peers: others, role, group: this.ctx.storage.kv.get<string>("name") });
    this.broadcast("presence_join", { peer }, ws);
  }

  private async admin(ws: WebSocket, from: string, data: Record<string, unknown>): Promise<void> {
    const { id, action, node_id } = data;
    const reply = (result: object) => send(ws, "admin_response", { id, ...result });
    if (this.members.role(from) !== "admin") return reply({ error: "only an admin can do that" });
    switch (action) {
      case "create_invite": {
        const code = crypto.randomUUID().replaceAll("-", "");
        const result = this.members.createInvite(await sha256(code));
        return reply("error" in result ? result : { code, ...result });
      }
      case "cancel_invites":
        this.members.cancelInvites();
        return reply({});
      case "set_group_name":
        if (typeof data.name !== "string") return reply({ error: "a group needs a name" });
        this.ctx.storage.kv.put("name", [...data.name].slice(0, MAX_DISPLAY_NAME).join(""));
        return reply({});
      case "list_members":
        return reply({ members: this.members.list(), pending_invites: this.members.pendingInvites() });
      case "remove_member": {
        // Refusing this also means a group can't lose its last admin.
        if (node_id === from) return reply({ error: "you can't remove yourself" });
        if (typeof node_id !== "string" || !this.members.remove(node_id)) return reply({ error: "no such member" });
        for (const { ws: target, conn } of this.connections()) {
          if (conn.peer?.node_id === node_id) {
            attach(target, null);
            close(target, CLOSE_REMOVED, "removed");
          }
        }
        // Sent even if they are offline: others may still hold a direct connection.
        this.broadcast("presence_leave", { node_id, removed: true });
        return reply({});
      }
      default:
        return reply({ error: "unknown action" });
    }
  }

  private relay(from: string, data: Record<string, unknown>): void {
    const { to, payload } = data;
    if (typeof payload !== "string" && payload !== null) return;
    // Best effort: the sender relies on WebRTC timeouts.
    const target = this.connections().find(({ conn }) => conn.peer?.node_id === to);
    if (target) send(target.ws, "relay", { from, to, payload }); // from is ours, never the sender's claim
  }

  private broadcast(type: string, data: object, except?: WebSocket): void {
    for (const { ws, conn } of this.connections()) {
      if (conn.peer && ws !== except) send(ws, type, data);
    }
  }

  private reject(ws: WebSocket, message: string, code?: string): void {
    send(ws, "error", { message, code });
    this.drop(ws, 1008, message);
  }

  /** Forgets a connection, closes it and tells the others. Safe to repeat. */
  private drop(ws: WebSocket, code: number, reason: string): void {
    const peer = attachment(ws)?.peer;
    attach(ws, null);
    close(ws, code, reason);
    if (peer) this.broadcast("presence_leave", { node_id: peer.node_id });
  }

  private allow(ws: WebSocket): boolean {
    const now = Date.now();
    const b = this.buckets.get(ws) ?? { tokens: RELAY_BURST, at: now };
    b.tokens = Math.min(RELAY_BURST, b.tokens + ((now - b.at) / 1000) * RELAYS_PER_SECOND) - 1;
    b.at = now;
    this.buckets.set(ws, b);
    return b.tokens >= 0;
  }
}

const attach = (ws: WebSocket, a: Attachment | null) => ws.serializeAttachment(a);
const attachment = (ws: WebSocket) => ws.deserializeAttachment() as Attachment | null;

function send(ws: WebSocket, type: string, data: object): void {
  try {
    ws.send(JSON.stringify({ type, data }));
  } catch {
    // It is closing; its close event does the cleanup.
  }
}

function close(ws: WebSocket, code: number, reason: string): void {
  try {
    ws.close(code, reason);
  } catch {
    // Already closed.
  }
}

function parse(raw: string | ArrayBuffer): { type: string; data: Record<string, unknown> } | null {
  try {
    const msg = JSON.parse(typeof raw === "string" ? raw : new TextDecoder().decode(raw));
    return typeof msg?.type === "string" && typeof msg.data === "object" && msg.data !== null ? msg : null;
  } catch {
    return null;
  }
}

/** Mirrors signalserver.validRegister. Returns null if anything is off. */
async function verifyRegister(data: Record<string, unknown>, nonce: string): Promise<Peer | null> {
  const { node_id, public_key, display_name, signature } = data;
  if (typeof node_id !== "string" || typeof public_key !== "string" || typeof signature !== "string") return null;
  try {
    const pub = fromBase64(public_key);
    if (pub.length !== 32) return null;
    if (node_id !== nodeID(await crypto.subtle.digest("SHA-256", pub))) return null;
    // identity.DomainRegister, a zero byte, then the nonce (see identity.Domain).
    const signed = new Uint8Array([...new TextEncoder().encode("p2p-hls/register/v1\0"), ...fromBase64(nonce)]);
    const key = await crypto.subtle.importKey("raw", pub, "Ed25519", false, ["verify"]);
    if (!(await crypto.subtle.verify("Ed25519", key, fromBase64(signature), signed))) return null;
    const name = typeof display_name === "string" ? display_name : "";
    return { node_id, public_key, display_name: [...name].slice(0, MAX_DISPLAY_NAME).join("") };
  } catch {
    return null; // bad base64 or not a valid key
  }
}

async function sha256(s: string): Promise<string> {
  return toBase64(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s))));
}

/** Lowercase unpadded base32, as identity.NodeIDFromPublicKey. */
function nodeID(hash: ArrayBuffer): string {
  let out = "";
  let bits = 0;
  let acc = 0;
  for (const byte of new Uint8Array(hash)) {
    acc = (acc << 8) | byte;
    for (bits += 8; bits >= 5; bits -= 5) out += "abcdefghijklmnopqrstuvwxyz234567"[(acc >> (bits - 5)) & 31];
    acc &= (1 << bits) - 1;
  }
  if (bits > 0) out += "abcdefghijklmnopqrstuvwxyz234567"[(acc << (5 - bits)) & 31];
  return out;
}

const toBase64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));
const fromBase64 = (s: string) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
