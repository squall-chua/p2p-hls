// Entry point: serves the join page and hands connections to the group's Room, which
// decides who gets in. A group is at /g/<id>/; the one without an id came first.
import { joinPage } from "./join.ts";
import type { Room } from "./room.ts";

export { Room } from "./room.ts";

export interface Env {
  ROOM: DurableObjectNamespace<Room>;
  SIGNALING_TOKEN: string; // the owner key: whoever connects with it becomes an admin, of a new group too
}

export default {
  async fetch(request, env) {
    const { pathname } = new URL(request.url);
    if (pathname === "/healthz") return new Response("ok\n");
    const [, group, page] = /^(?:\/g\/([a-z0-9]{10}))?\/(ws|join)$/.exec(pathname) ?? [];
    if (page === "join") return joinPage();
    if (page !== "ws") return new Response("not found\n", { status: 404 });
    if (!env.SIGNALING_TOKEN) return new Response("SIGNALING_TOKEN is not set\n", { status: 503 });
    return env.ROOM.getByName(group ? `g/${group}` : "main").fetch(request);
  },
} satisfies ExportedHandler<Env>;
