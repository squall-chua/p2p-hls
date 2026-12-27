// Test-only Worker for `make worker-test`; never deployed. ?room=x gives a test its
// own Room and skips the token check. The name's prefix selects tighter limits.
import worker, { type Env } from "../src/index.ts";
import { Room as RealRoom } from "../src/room.ts";

export class Room extends RealRoom {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    const name = ctx.id.name ?? "";
    console.log("room started:", name);
    if (name.startsWith("max1-")) this.maxClients = 1;
    if (name.startsWith("fast-")) {
      this.handshakeTimeout = this.silenceTimeout = 1500;
      this.sweepInterval = 500;
    }
  }
}

export default {
  fetch(request, env) {
    const room = new URL(request.url).searchParams.get("room");
    return room ? env.ROOM.getByName(room).fetch(request) : worker.fetch(request, env);
  },
} satisfies ExportedHandler<Env>;
