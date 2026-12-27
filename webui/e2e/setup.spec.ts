import { expect, test } from '@playwright/test'
import { type ChildProcess, spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { BIN_NODE, BIN_SIGNAL, ensureBinaries } from './harness'

// First run, end to end: an empty config dir, a real signaling server and the
// real node binary.
const SERVER = '127.0.0.1:8090'
const APP = 'http://127.0.0.1:8803'
let dir: string
let procs: ChildProcess[] = []

test.beforeAll(async () => {
  ensureBinaries()
  dir = mkdtempSync(path.join(tmpdir(), 'p2p-setup-'))
  procs.push(spawn(BIN_SIGNAL, ['--addr', SERVER], { env: { ...process.env, SIGNAL_TOKEN: 'tok' } }))
  procs.push(spawn(BIN_NODE, ['--config-dir', dir, '--bridge-addr', '127.0.0.1:8803', '--no-open']))
  await expect.poll(() => fetch(APP).then((r) => r.status, () => 0)).toBe(200)
})
test.afterAll(() => {
  for (const p of procs) p.kill('SIGKILL')
  procs = []
  rmSync(dir, { recursive: true, force: true })
})

test('a new user joins with an invite link and can pass it on', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.goto(APP)
  await page.getByLabel('Invite code').fill(`http://${SERVER}/join#wrong`)
  await page.getByLabel('Your name').fill('Alice')
  await page.getByRole('button', { name: 'Join' }).click()
  await expect(page.getByRole('alert')).toContainText('The server refused this invite')

  await page.getByLabel('Invite code').fill(`http://${SERVER}/join#tok`)
  await page.getByRole('button', { name: 'Join' }).click()
  await expect(page.getByRole('heading', { name: 'Just you for now' })).toBeVisible()
  await expect(page.getByText('Connected', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: 'Invite', exact: true }).click()
  await page.getByRole('button', { name: 'Create invite' }).click()
  await expect(page.getByLabel('Invite link')).toHaveValue(`http://${SERVER}/join#tok`)
  await expect(page.getByRole('button', { name: 'Copy only the code' })).toHaveCount(0) // the server isn't built in

  // Sharing a folder restarts the app in place; the page comes back by itself.
  await page.keyboard.press('Escape')
  const videos = path.join(dir, 'my videos')
  mkdirSync(videos)
  mkdirSync(path.join(videos, 'Trips'))
  mkdirSync(path.join(dir, 'other'))
  await page.goto(`${APP}/folders`)
  // Start the chooser in the test's folder instead of the real home folder.
  await page.route('**/api/browse?path=', (route) => route.continue({ url: `${APP}/api/browse?path=${encodeURIComponent(dir)}` }))
  await page.getByRole('button', { name: 'Add a folder' }).click()
  const find = page.getByLabel('Find a folder here, or paste its path')
  await find.fill('VID')
  await expect(page.getByRole('button', { name: 'other', exact: true })).toHaveCount(0)
  await find.press('Enter') // the only match
  await page.getByRole('button', { name: 'Trips' }).click()
  await expect(page.getByText('No folders inside this one.')).toBeVisible()
  await page.getByLabel('Path', { exact: true }).getByRole('button', { name: path.basename(dir) }).click()
  await expect(page.getByRole('button', { name: 'other', exact: true })).toBeVisible()
  await find.fill('/does/not/exist')
  await find.press('Enter')
  await expect(page.getByRole('alert')).toContainText("can't open")
  await page.evaluate((p) => navigator.clipboard.writeText(p), `"${videos}"`) // as Explorer copies it
  await find.fill('')
  await find.press('Control+v')
  await expect(page.getByRole('button', { name: 'Trips' })).toBeVisible()
  await page.getByRole('button', { name: 'Use this folder' }).click()
  await expect(page.getByRole('button', { name: `Remove ${videos}` })).toBeVisible()
  await expect(page.getByText('Connected', { exact: true })).toBeVisible()

  // Losing the server shows up without a reload.
  procs[0]!.kill('SIGKILL')
  await expect(page.getByText("Can't reach the server")).toBeVisible()

  await page.getByRole('button', { name: 'Quit', exact: true }).click()
  await page.getByRole('button', { name: 'Quit P2P HLS' }).click()
  await expect(page.getByRole('heading', { name: 'P2P HLS is closed' })).toBeVisible()
  await expect.poll(() => procs[1]!.exitCode).toBe(0)
})
