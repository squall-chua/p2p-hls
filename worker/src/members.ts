// Who belongs to the group, and the invites that let others in. Kept in the Durable
// Object's own SQLite database. Calls are synchronous, so each one is atomic.

export type Role = "admin" | "member";

const MAX_INVITES = 100; // unused ones

type Member = { node_id: string; display_name: string; role: Role; joined_at: number };

export class Members {
  inviteLifetime = 7 * 86_400_000;

  constructor(private sql: SqlStorage) {}

  /** Call before anything else can touch a new group. */
  prepare(): void {
    this.sql.exec(`
      CREATE TABLE IF NOT EXISTS members (
        node_id TEXT PRIMARY KEY, display_name TEXT NOT NULL, role TEXT NOT NULL, joined_at INTEGER NOT NULL
      );
      CREATE TABLE IF NOT EXISTS invites (hash TEXT PRIMARY KEY, expires_at INTEGER NOT NULL);
    `);
  }

  /**
   * Decides whether a Node that proved its identity gets in, and as what. code is
   * the hash of what it presented. An invite is only used up by someone who isn't a
   * member yet, so retrying after a lost connection is safe.
   */
  admit(node: { node_id: string; display_name: string }, code: string | undefined, ownerKey: string): Role | null {
    const { node_id, display_name } = node;
    let role = this.role(node_id);
    if (code === ownerKey) role = "admin";
    if (!role && code) {
      const used = this.sql.exec("DELETE FROM invites WHERE hash = ? AND expires_at > ? RETURNING 1", code, Date.now());
      if (used.toArray().length > 0) role = "member";
    }
    if (!role) return null;
    this.sql.exec(
      `INSERT INTO members VALUES (?1, ?2, ?3, ?4) ON CONFLICT DO UPDATE SET display_name = ?2, role = ?3
       WHERE display_name <> ?2 OR role <> ?3`,
      node_id, display_name, role, Date.now(),
    );
    return role;
  }

  role(nodeID: string): Role | null {
    return this.sql.exec<{ role: Role }>("SELECT role FROM members WHERE node_id = ?", nodeID).toArray()[0]?.role ?? null;
  }

  list(): Member[] {
    return this.sql.exec<Member>("SELECT * FROM members ORDER BY joined_at").toArray();
  }

  remove(nodeID: string): boolean {
    return this.sql.exec("DELETE FROM members WHERE node_id = ? RETURNING 1", nodeID).toArray().length > 0;
  }

  /** Takes the code's hash: the code itself is only ever shown to its creator. */
  createInvite(hash: string): { expires_at: number } | { error: string } {
    if (this.pendingInvites() >= MAX_INVITES) return { error: "too many unused invites; cancel them first" };
    const expires_at = Date.now() + this.inviteLifetime;
    this.sql.exec("INSERT INTO invites VALUES (?, ?)", hash, expires_at);
    return { expires_at };
  }

  cancelInvites(): void {
    this.sql.exec("DELETE FROM invites");
  }

  pendingInvites(): number {
    this.sql.exec("DELETE FROM invites WHERE expires_at <= ?", Date.now());
    return this.sql.exec<{ n: number }>("SELECT COUNT(*) AS n FROM invites").one().n;
  }
}
