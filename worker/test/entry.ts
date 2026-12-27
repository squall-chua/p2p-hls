// Test-only Worker for `make worker-test`; never deployed. ?room=x gives a test its
// own Room, open to everyone unless its name starts with "members-". Other prefixes
// select tighter limits.
import worker, { type Env } from "../src/index.ts";
import { Room as RealRoom } from "../src/room.ts";

export class Room extends RealRoom {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    const name = ctx.id.name ?? "";
    this.open = !/^(main$|g\/|members-)/.test(name);
    if (name.startsWith("members-brief-")) this.members.inviteLifetime = 1000;
    if (name.startsWith("max1-")) this.maxClients = 1;
    if (/^(members-)?fast-/.test(name)) {
      this.handshakeTimeout = this.silenceTimeout = 1500;
      this.sweepInterval = 500;
    }
  }

  async stored(): Promise<boolean> {
    return [...this.ctx.storage.sql.exec("SELECT 1 FROM sqlite_master WHERE name = 'members'")].length > 0;
  }
}

export default {
  async fetch(request, env) {
    const params = new URL(request.url).searchParams;
    const room = params.get("room");
    if (room && params.has("stored")) {
      const stub = env.ROOM.getByName(room) as unknown as DurableObjectStub<Room>;
      return new Response(String(await stub.stored()));
    }
    return room ? env.ROOM.getByName(room).fetch(request) : worker.fetch(request, env);
  },
} satisfies ExportedHandler<Env>;
