import { expect, test, type Page } from '@playwright/test'
import { type ChildProcess, spawn } from 'node:child_process'
import { existsSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { BIN_NODE, ensureBinaries } from './harness'

// One-time invites through the UI: the real Worker in Cloudflare's local runtime
// and two real nodes that have never been set up.
const WORKER_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../worker')
const WRANGLER = path.join(WORKER_DIR, 'node_modules/.bin/wrangler')
const SERVER = 'http://127.0.0.1:8796'
const ADMIN = 'http://127.0.0.1:8804'
const FRIEND = 'http://127.0.0.1:8805'
let dir: string
const procs: ChildProcess[] = []

test.skip(!existsSync(WRANGLER), 'run npm ci in worker/ first')

test.beforeAll(async () => {
  ensureBinaries()
  dir = mkdtempSync(path.join(tmpdir(), 'p2p-group-'))
  procs.push(spawn(WRANGLER, [
    'dev', '--ip', '127.0.0.1', '--port', new URL(SERVER).port, '--inspector-port', '0',
    '--persist-to', path.join(dir, 'state'), '--var', 'SIGNALING_TOKEN:ownerkey',
  ], { cwd: WORKER_DIR, stdio: 'ignore', env: { ...process.env, WRANGLER_SEND_METRICS: 'false' } }))
  for (const url of [ADMIN, FRIEND]) {
    const { port, host } = new URL(url)
    procs.push(spawn(BIN_NODE, ['--config-dir', path.join(dir, port), '--bridge-addr', host, '--no-open'], {
      env: { ...process.env, P2P_HLS_SERVER: SERVER },
    }))
  }
  for (const url of [`${SERVER}/healthz`, ADMIN, FRIEND]) {
    await expect.poll(() => fetch(url).then((r) => r.status, () => 0)).toBe(200)
  }
})
test.afterAll(() => {
  // SIGTERM, so that wrangler also stops the runtime it started.
  for (const p of procs) p.kill('SIGTERM')
  rmSync(dir, { recursive: true, force: true })
})

async function join(page: Page, url: string, invite: string, name: string) {
  await page.goto(url)
  await page.getByLabel('Invite code').fill(invite)
  await page.getByLabel('Your name').fill(name)
  await page.getByRole('button', { name: 'Join', exact: true }).click()
}

async function createInvite(page: Page) {
  await page.getByRole('button', { name: 'Invite', exact: true }).click()
  await page.getByRole('button', { name: 'Create invite' }).click()
  await page.getByRole('button', { name: 'Copy only the code' }).click()
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible()
  await page.keyboard.press('Escape')
  return page.evaluate(() => navigator.clipboard.readText())
}

test('an owner starts groups, invites someone, switches, and removes them again', async ({ browser }) => {
  test.setTimeout(60_000)
  const admin = await (await browser.newContext({ permissions: ['clipboard-read', 'clipboard-write'] })).newPage()
  const friend = await browser.newPage()
  await admin.goto(ADMIN)
  await admin.getByRole('button', { name: 'Start a new group' }).click()
  await admin.getByLabel('Group name').fill('Film club')
  await admin.getByLabel('Owner key').fill('wrong')
  await admin.getByLabel('Your name').fill('Olive')
  await admin.getByRole('button', { name: 'Start group' }).click()
  await expect(admin.getByRole('alert')).toContainText("isn't the server's owner key")
  await admin.getByLabel('Owner key').fill('ownerkey')
  await admin.getByRole('button', { name: 'Start group' }).click()
  await expect(admin.getByRole('heading', { name: 'Just you for now' })).toBeVisible()
  await expect(admin.getByRole('button', { name: 'Group: Film club' })).toBeVisible()

  const invite = await createInvite(admin)
  expect(invite).toMatch(/^[a-z0-9]{10}-[0-9a-f]{32}$/)
  await admin.getByRole('link', { name: 'People' }).click()
  await expect(admin.getByRole('heading', { name: 'Everyone in the group' })).toBeVisible()
  await expect(admin.getByText('1 unused invite')).toBeVisible()

  await join(friend, FRIEND, invite, 'Bob')
  await expect(friend.getByRole('heading', { name: 'Olive is here' })).toBeVisible()
  await expect(friend.getByRole('button', { name: 'Group: Film club' })).toBeVisible()
  await expect(friend.getByRole('button', { name: 'Invite', exact: true })).toHaveCount(0)
  await expect(admin.getByText('unused invite')).toHaveCount(0)

  // A second group: Olive leaves Bob's sight, and comes back by switching.
  await admin.getByRole('button', { name: 'Group: Film club' }).click()
  await admin.getByRole('menuitem', { name: 'Join or start a group' }).click()
  await admin.getByRole('button', { name: 'Start a new group' }).click()
  await admin.getByLabel('Group name').fill('Family')
  await admin.getByLabel('Owner key').fill('ownerkey')
  await admin.getByRole('button', { name: 'Start group' }).click()
  await expect(admin.getByRole('button', { name: 'Group: Family' })).toBeVisible()
  await expect(admin.getByRole('heading', { name: 'Just you for now' })).toBeVisible()
  await expect(friend.getByRole('heading', { name: 'Just you for now' })).toBeVisible()
  await admin.getByRole('button', { name: 'Group: Family' }).click()
  await admin.getByRole('menuitemcheckbox', { name: 'Film club' }).click()
  await expect(admin.getByRole('heading', { name: 'Bob is here' })).toBeVisible()

  await admin.goto(`${ADMIN}/groups`)
  await admin.getByRole('button', { name: 'Forget Family' }).click()
  await admin.getByRole('button', { name: 'Forget now' }).click()
  await expect(admin.getByRole('button', { name: 'Switch to Family' })).toHaveCount(0)

  await admin.getByRole('link', { name: 'People' }).click()
  await admin.getByRole('button', { name: 'Remove Bob' }).click()
  await admin.getByRole('button', { name: 'Remove now' }).click()
  await expect(admin.getByRole('button', { name: 'Remove Bob' })).toHaveCount(0)
  await expect(friend.getByText("You're not in this group")).toBeVisible()
})
