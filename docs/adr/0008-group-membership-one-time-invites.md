# Group membership: the Cloudflare server keeps a member list, joined by one-time invites

**Status:** accepted

A token shared by the whole group can't be taken back from one person, and a forwarded link keeps
working. The Cloudflare signaling server ([`worker/`](../../worker)) therefore admits **Nodes, not
tokens**: it stores a list of member Node IDs. A Node proves its ID with the existing registration
challenge (ADR 0003) and is let in if it

- is already a member,
- presents an unused invite code, which is deleted in the same step that adds the Node, or
- presents the **owner key** (the `SIGNALING_TOKEN` secret), which makes it an **admin**.

Admins create invites (valid for 7 days, stored only as a hash), cancel unused ones, and remove
members. Removal disconnects the member and tells everyone else, who drop their direct connection.

**Why:**
- The code travels exactly like the old shared token (bearer header, `/join#` link), so one client
  works with both kinds of server. The snapshot's `role` tells it which it is talking to.
- After joining, the identity key is the only credential. Neither the invite nor the owner key is
  written to `config.toml`.

**Consequences:**
- Membership can only be judged after the challenge, so anyone may open a connection. Unregistered
  connections are limited in total and per IP address and time out after 10 seconds.
- Membership belongs to a Node: a second computer, or a lost `identity.key`, needs its own invite.
- An admin can remove any other admin but not themselves. If the owner key leaks, replace the secret,
  join again with the new one, and remove whoever got in.
- The self-hosted Go server stays stateless and keeps the shared token. Groups there have no roles
  and no way to remove one person other than changing the token.
- Dropping connections relies on the other Nodes cooperating; it protects them, not anything the
  removed member already downloaded.

**Several groups on one server.** Each group is its own Durable Object at `/g/<id>/`, with its own
members, invites and name; the first one, without an id, stays at `/ws`. Starting a group is nothing
special: the app makes up an id and connects there with the owner key. So only the server's owner can,
and there is no endpoint for strangers to create groups with. An address without members is erased
again within minutes.

An invite code is `<group>-<secret>`. It is enough on its own because the app has one server built in;
invites for other servers have to be links. A Node is in one group at a time and restarts to switch,
because everything it does (presence, sessions, parties) hangs off one signaling connection.
