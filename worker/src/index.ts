// Entry point: checks the access token, then hands the connection to the Room.
import type { Room } from "./room.ts";

export { Room } from "./room.ts";

export interface Env {
  ROOM: DurableObjectNamespace<Room>;
  SIGNALING_TOKEN: string;
}

export default {
  async fetch(request, env) {
    const { pathname } = new URL(request.url);
    if (pathname === "/healthz") return new Response("ok\n");
    if (pathname !== "/ws") return new Response("not found\n", { status: 404 });
    if (!env.SIGNALING_TOKEN) return new Response("SIGNALING_TOKEN is not set\n", { status: 503 });
    if (!(await authorized(request, env.SIGNALING_TOKEN))) return new Response("unauthorized\n", { status: 401 });
    return env.ROOM.getByName("main").fetch(request);
  },
} satisfies ExportedHandler<Env>;

async function authorized(request: Request, token: string): Promise<boolean> {
  // Hashing gives both sides the same length, which timingSafeEqual needs.
  const hash = (s: string) => crypto.subtle.digest("SHA-256", new TextEncoder().encode(s));
  const got = request.headers.get("Authorization") ?? "";
  return crypto.subtle.timingSafeEqual(await hash(got), await hash("Bearer " + token));
}
