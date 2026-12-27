import { expect, test } from '@playwright/test'
import { type Cluster, startCluster } from './harness'

let cluster: Cluster

test.beforeAll(async () => {
  cluster = await startCluster()
})
test.afterAll(async () => {
  await cluster?.teardown()
})

// This is the integration smoke. It boots a real
// signal-server + two real Go nodes and drives the browser party flow up to and
// including the cross-node Join button rendering. That alone exercises the full
// stack: bridge bootstrap injection, the host's library + StartParty, two nodes
// discovering each other over the signal-server, a real WebRTC catalog browse
// from the viewer, and party-live state propagating across the mesh into the
// viewer's UI as a Join button. The actual viewer->host JoinParty navigation and
// sync is covered by the second test below.
test('host starts a party; viewer browses it cross-node and sees Join', async ({ browser }) => {
  // --- Host: load dashboard, start a party from the library title ---
  // Loading the bridge URL injects window.__P2P__ (token + nodeId), so the
  // dashboard reports the host's own Library and bridge.nodeId is the host's id.
  const hostCtx = await browser.newContext()
  const hostPage = await hostCtx.newPage()
  await hostPage.goto(cluster.hostURL)

  // The sample clip must be listed in the host's Library.
  await expect(hostPage.getByRole('heading', { name: 'clip' })).toBeVisible()

  await hostPage.getByRole('button', { name: /start party/i }).first().click()
  // startParty -> navigateTo(/watch/{hostId}/{cid}?party=1): host role, AudienceStrip.
  await expect(hostPage).toHaveURL(/\/watch\//)
  // The host's Audience holds remote VIEWERS only (the host is never its own
  // member), so with no viewer joined yet it renders "0 watching".
  await expect(hostPage.getByText(/0 watching/)).toBeVisible()

  // Returning to the dashboard, the "Now watching" panel reflects the live party
  // (server-side party state survives navigating the browser away from /watch).
  await hostPage.goto(cluster.hostURL)
  await expect(hostPage.getByText(/Hosting/)).toBeVisible()
  await expect(hostPage.getByRole('link', { name: /resume/i })).toBeVisible()

  // --- Viewer: load its own bridge (token injected), then open the host's peer page ---
  // We navigate to the peer page only AFTER the party is live: the peer page loads
  // the catalog once on mount, and the Join button is gated on partyLive.
  const viewerBase = new URL(cluster.viewerURL).origin
  const viewerCtx = await browser.newContext()
  const viewerPage = await viewerCtx.newPage()
  await viewerPage.goto(cluster.viewerURL) // dashboard: injects window.__P2P__ (token)
  // Give the two nodes a moment to discover each other so the P2P catalog browse
  // (a real WebRTC round-trip) succeeds on first load.
  await viewerPage.waitForTimeout(2_000)
  await viewerPage.goto(`${viewerBase}/peer/${cluster.hostNodeId}`)

  // The clip must show up in the host's catalog (real cross-node P2P browse) and,
  // because the host's party is live, be annotated as a live party with a Join
  // button. Seeing the Join button proves partyLive propagated across the mesh.
  await expect(viewerPage.getByRole('heading', { name: 'clip' })).toBeVisible({ timeout: 30_000 })
  await expect(viewerPage.getByText(/Party\s+\d+ watching/)).toBeVisible({ timeout: 30_000 })
  await expect(viewerPage.getByRole('button', { name: /join/i }).first())
    .toBeVisible({ timeout: 30_000 })
})

// Full viewer->host join + sync. The bridge's bodiless HTTP 200/202 responses
// (e.g. /api/party/join in internal/bridge/api.go) are now handled by the SPA
// client (webui/app/composables/useBridge.ts reads the body as text and only
// JSON.parses when non-empty), so joinParty() resolves and the viewer navigates
// to the watch page. This drives the full cross-node sync: host starts a party,
// the viewer browses it over WebRTC, joins, reaches /watch/ as a viewer (Synced),
// and the host's AudienceStrip reflects the one remote viewer ("1 watching").
test('viewer joins the party and syncs cross-node', async ({ browser }) => {
  const viewerBase = new URL(cluster.viewerURL).origin
  const hostCtx = await browser.newContext()
  const hostPage = await hostCtx.newPage()
  await hostPage.goto(cluster.hostURL)
  await hostPage.getByRole('button', { name: /start party/i }).first().click()
  // startParty -> navigateTo(/watch/{hostId}/{cid}?party=1): host role, AudienceStrip.
  await expect(hostPage).toHaveURL(/\/watch\//)
  // No viewer has joined yet: the host is never its own audience member.
  await expect(hostPage.getByText(/0 watching/)).toBeVisible()

  const viewerCtx = await browser.newContext()
  const viewerPage = await viewerCtx.newPage()
  // As if everything happened within a second of the page loading.
  await viewerPage.addInitScript(() => { performance.now = () => 500 })
  await viewerPage.goto(cluster.viewerURL)
  await viewerPage.waitForTimeout(2_000)
  await viewerPage.goto(`${viewerBase}/peer/${cluster.hostNodeId}`)
  await viewerPage.getByRole('button', { name: /join/i }).first().click({ timeout: 30_000 })

  // joinParty now resolves -> navigateTo(/watch/{hostId}/{cid}): viewer role; "Synced".
  await expect(viewerPage).toHaveURL(/\/watch\//, { timeout: 30_000 })
  await expect(viewerPage.getByText(/Synced/)).toBeVisible({ timeout: 30_000 })
  // 1 remote viewer joined => the host's AudienceStrip shows "1 watching".
  await expect(hostPage.getByText(/1 watching/)).toBeVisible({ timeout: 30_000 })

  // No title is so long, or window so narrow, that it costs someone a button.
  for (const [page, last] of [[hostPage, 'End party'], [viewerPage, 'Leave']] as const) {
    const size = page.viewportSize()!
    const title = page.locator('span.truncate').first()
    await title.evaluate((e) => { e.textContent = '[Group] Some Series S2 - 12 (720p) [47959A2E] '.repeat(3) })
    for (const width of [1280, 1000, 800, 600, 420]) {
      await page.setViewportSize({ width, height: 600 })
      for (const name of ['Back', 'Chat', last, 'Full screen']) {
        const box = await page.locator(`a[aria-label="${name}"], button:has-text("${name}"), button[aria-label="${name}"]`).boundingBox()
        expect(box!.x, `${name} at ${width}`).toBeGreaterThanOrEqual(0)
        expect(box!.x + box!.width, `${name} at ${width}`).toBeLessThanOrEqual(width)
        expect(box!.y + box!.height, `${name} at ${width}, on one line`).toBeLessThan(48)
      }
    }
    await page.setViewportSize(size)
  }

  // The message box is there only while it is used.
  const box = viewerPage.getByLabel('Message everyone watching')
  await expect(box).toHaveCount(0)
  await viewerPage.keyboard.press('Enter')
  await expect(box).toBeFocused()
  await box.pressSequentially('hello there')
  await box.press('Enter')
  await expect(box).toHaveCount(0)
  await expect(hostPage.locator('.danmaku-item')).toContainText('hello there', { timeout: 5000 })

  await hostPage.mouse.move(310, 310) // the messages are lower while the buttons show
  await hostPage.waitForTimeout(300)
  const row = await hostPage.getByRole('button', { name: 'End party' }).boundingBox()
  const comment = await hostPage.locator('.danmaku-item').boundingBox()
  const gap = comment!.y - (row!.y + row!.height)
  expect(gap).toBeGreaterThanOrEqual(0)
  expect(gap).toBeLessThan(12)

  // Clicking the video and Space play and pause, whatever has the focus.
  const hostVideo = hostPage.locator('video')
  await hostVideo.evaluate((v: HTMLVideoElement) => { v.muted = true; v.pause() })
  const click = () => hostVideo.click({ position: { x: 200, y: 200 } })
  const space = () => hostPage.keyboard.press('Space')
  const blur = () => hostPage.evaluate(() => (document.activeElement as HTMLElement).blur())
  for (const [press, paused] of [[click, false], [space, true], [blur, true], [space, false], [click, true]] as const) {
    await press()
    await hostPage.waitForTimeout(150) // long enough to see it flip back
    await expect(hostVideo).toHaveJSProperty('paused', paused)
  }

  // Full screen has to include them: it is the player that grows, not the video alone.
  await hostPage.locator('video').dblclick({ position: { x: 200, y: 200 } })
  await expect.poll(() => hostPage.evaluate(() => !!document.fullscreenElement?.querySelector('.danmaku-item'))).toBe(true)
  await expect(hostPage.getByRole('button', { name: 'Leave full screen' })).toBeAttached()
  await hostPage.keyboard.press('f')
  await expect.poll(() => hostPage.evaluate(() => document.fullscreenElement)).toBeNull()
  await hostPage.mouse.move(300, 300)
  await hostPage.getByRole('button', { name: 'Full screen' }).click()
  await expect(hostPage.getByRole('button', { name: 'Leave full screen' })).toBeAttached()
  await space() // plays or pauses, rather than pressing that button again
  await hostPage.waitForTimeout(150)
  expect(await hostPage.evaluate(() => !!document.fullscreenElement)).toBe(true)
  await hostPage.keyboard.press('f')

  await viewerPage.mouse.move(300, 300)
  const chat = viewerPage.getByRole('button', { name: 'Chat' })
  await chat.click()
  await expect(box).toBeFocused()
  await box.pressSequentially('not sent')
  await box.press('Escape')
  await expect(box).toHaveCount(0)
  await chat.click()
  await expect(box).toHaveValue('not sent') // the draft is kept
  await box.fill('')
  await expect(box).toHaveCount(0, { timeout: 8000 }) // unused, though the mouse is over the video
  await expect(viewerPage.getByText(/Synced/).locator('xpath=ancestor::div[contains(@class,"transition-opacity")]')).toHaveCSS('opacity', '0')

  // With the buttons gone, the messages use their space, and Enter doesn't bring them back.
  const buttons = viewerPage.getByRole('button', { name: 'Leave' }).locator('xpath=ancestor::div[contains(@class,"transition-opacity")]')
  const messages = viewerPage.locator('video + div')
  await expect(messages).toHaveCSS('top', '12px')
  await viewerPage.keyboard.press('Enter')
  await expect(box).toBeFocused()
  await expect(buttons).toHaveCSS('opacity', '0')
  await box.press('Enter') // nothing written: never mind
  await expect(box).toHaveCount(0)
  await viewerPage.waitForTimeout(300)
  await expect(buttons).toHaveCSS('opacity', '0')
  await viewerPage.mouse.move(400, 300)
  await expect(messages).toHaveCSS('top', '48px')
})

test('a running party is easy to find and join', async ({ browser }) => {
  const [host, viewer] = [cluster.hostURL, cluster.viewerURL].map((u) => new URL(u))
  const page = await (await browser.newContext()).newPage()
  const post = async (to: URL, path: string, data = {}) => {
    const res = await page.request.post(to.origin + path, { data, headers: { Authorization: `Bearer ${to.searchParams.get('token')}` } })
    expect(res.ok()).toBe(true)
  }
  await post(viewer, '/api/party/leave') // left in one by an earlier test
  await post(host, '/api/party/end')
  const home = page.getByRole('heading', { name: 'Watching now' })
  const dot = page.getByText('A party is on')
  await page.goto(viewer.href)
  await expect(page.getByText('Host', { exact: true })).toBeVisible()
  await expect(home).toHaveCount(0, { timeout: 15_000 })
  await page.getByRole('link', { name: 'My folders' }).click()
  await expect(dot).toHaveCount(0)

  await post(host, '/api/party/start', { contentId: cluster.contentId })
  const notice = page.getByText('Host started a party')
  await expect(notice.first()).toBeVisible({ timeout: 15_000 })
  await expect(dot).toBeAttached()
  await page.getByRole('link', { name: /^Watch/ }).click()
  await expect(home).toBeVisible()
  await expect(page.getByRole('listitem').filter({ hasText: "Host's party" })).toContainText('clip')
  await expect(page.getByText('Hosting', { exact: true })).toBeVisible()
  await page.getByRole('main').getByRole('button', { name: "Join Host's party" }).last().click()
  await expect(page.getByText(/Synced/)).toBeVisible()

  await post(host, '/api/party/end')
  await expect(page).toHaveURL(viewer.origin + '/')
  await expect(home).toHaveCount(0, { timeout: 15_000 })
  await page.close()
})

// The player loads the master playlist, so the sidecar subtitle must show up as a
// track with cues, for a remote Viewer as well as the owner.
test('remote viewer gets the poster and the subtitle track', async ({ browser }) => {
  const viewerBase = new URL(cluster.viewerURL).origin
  const page = await (await browser.newContext()).newPage()
  await page.goto(`${viewerBase}/peer/${cluster.hostNodeId}`)
  await expect(page.locator('img[src$="/thumb.jpg"]').first()).toHaveJSProperty('naturalWidth', 480)

  await page.goto(`${viewerBase}/watch/${cluster.hostNodeId}/${cluster.contentId}`)
  await expect.poll(() => page.locator('video').evaluate((v: HTMLVideoElement) => {
    const t = [...v.textTracks].find((t) => t.language === 'eng')
    return [...(t?.cues ?? [])].map((c) => (c as VTTCue).text)
  })).toContain('hello subtitle')
  // In step with the picture: counted from the first frame, which isn't quite at 0.
  await expect.poll(() => page.locator('video').evaluate((v: HTMLVideoElement) => v.readyState)).toBeGreaterThanOrEqual(2)
  const shown = await page.locator('video').evaluate((v: HTMLVideoElement) =>
    [...[...v.textTracks].find((t) => t.language === 'eng')!.cues!].find((c) => (c as VTTCue).text === 'five seconds in')!.startTime - v.buffered.start(0))
  expect(Math.abs(shown - 5)).toBeLessThan(0.05)
})

// Without a party there is no host to press play, so you have the controls yourself.
test("someone else's video plays without a party", async ({ browser }) => {
  const viewer = new URL(cluster.viewerURL)
  const page = await (await browser.newContext()).newPage()
  await page.request.post(`${viewer.origin}/api/party/leave`, { // left in one by an earlier test
    headers: { Authorization: `Bearer ${viewer.searchParams.get('token')}` },
  })
  await page.goto(`${viewer.origin}/peer/${cluster.hostNodeId}`)
  await page.locator(`a[href="/watch/${cluster.hostNodeId}/${cluster.contentId}"]`).first().click()
  const video = page.locator('video')
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.readyState)).toBeGreaterThanOrEqual(2)
  await video.click({ position: { x: 200, y: 200 } })
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.currentTime), { timeout: 5000 }).toBeGreaterThan(1)
  await expect(video).toHaveJSProperty('controls', true)
  await expect(page.getByRole('button', { name: 'Leave', exact: true })).toHaveCount(0)
  await page.close()
})

// Until ffmpeg is done, the playlist has no end, which is how a live broadcast looks;
// a player joins those near the newest Segment.
test('a video that is still being converted starts at the beginning', async ({ browser }) => {
  const base = new URL(cluster.hostURL).origin
  const page = await (await browser.newContext()).newPage()
  await page.route('**/index.m3u8', async (route) => {
    const res = await route.fetch()
    await route.fulfill({ response: res, body: (await res.text()).replace('#EXT-X-ENDLIST', '') })
  })
  await page.goto(base)
  await page.goto(`${base}/watch/${cluster.hostNodeId}/${cluster.contentId}`)
  const video = page.locator('video')
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.readyState)).toBeGreaterThanOrEqual(2)
  await page.waitForTimeout(500)
  expect(await video.evaluate((v: HTMLVideoElement) => v.currentTime)).toBeLessThan(0.5)
  await page.unrouteAll({ behavior: 'ignoreErrors' })
  await page.close() // it would go on asking for the playlist
})

test('the volume goes beyond 100%', async ({ browser }) => {
  const base = new URL(cluster.hostURL).origin
  const page = await (await browser.newContext()).newPage()
  // Listen in on whatever is sent to the speakers.
  await page.addInitScript(() => {
    const connect = AudioNode.prototype.connect as any
    AudioNode.prototype.connect = function (this: AudioNode, to: any, ...rest: any[]) {
      if (to instanceof AudioDestinationNode) {
        const ear = this.context.createAnalyser()
        connect.call(this, ear)
        ;(window as any).loud = () => {
          const wave = new Float32Array(ear.fftSize)
          ear.getFloatTimeDomainData(wave)
          return Math.sqrt(wave.reduce((sum, x) => sum + x * x, 0) / wave.length)
        }
      }
      return connect.call(this, to, ...rest)
    } as any
  })
  await page.goto(base)
  await page.goto(`${base}/watch/${cluster.hostNodeId}/${cluster.contentId}`)
  const video = page.locator('video')
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.readyState)).toBeGreaterThanOrEqual(2)
  await video.click({ position: { x: 200, y: 200 } })
  const slider = page.getByLabel('Volume')
  const loud = () => page.evaluate(() => (window as any).loud?.() ?? 0)

  await slider.fill('50')
  await expect(video).toHaveJSProperty('volume', 0.5)
  expect(await page.evaluate(() => 'loud' in window)).toBe(false) // no amplifier unless needed

  await slider.fill('110')
  await expect(video).toHaveJSProperty('volume', 1)
  await expect.poll(loud).toBeGreaterThan(0.02)
  await page.waitForTimeout(300)
  const before = await loud()
  await slider.fill('300')
  await page.waitForTimeout(300)
  const ratio = (await loud()) / before
  expect(ratio).toBeGreaterThan(2.4) // 300 / 110 is 2.7
  expect(ratio).toBeLessThan(3)

  await video.evaluate((v: HTMLVideoElement) => { v.muted = true }) // as from the video's own bar
  await expect(slider).toHaveValue('0')
  await page.close()
})

test('restarting into an update takes a second press while someone is watching', async ({ browser }) => {
  const page = await (await browser.newContext()).newPage()
  let watched = false
  let installs = 0
  await page.route('**/api/update', (route) => {
    if (route.request().method() === 'POST') { installs++; return route.fulfill({ body: '' }) }
    return route.fulfill({ json: { version: 'v9.8.7', ready: true, notes: 'https://example.com/', watched } })
  })
  await page.goto(cluster.hostURL)
  await expect(page.getByText('Version 9.8.7 is ready')).toBeVisible()
  watched = true // since the page asked
  await page.getByRole('button', { name: 'Restart to update' }).click()
  await expect(page.getByText('Someone is watching from you.')).toBeVisible()
  expect(installs).toBe(0)
  await page.getByRole('button', { name: 'Restart anyway' }).click()
  await expect(page.getByText('Updating.')).toBeVisible()
  await expect.poll(() => installs).toBe(1)
  await page.close()
})
