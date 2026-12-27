import { afterEach, expect, test, vi } from 'vitest'
import { attachPlayer } from '../app/lib/player'

class FakeSocket extends EventTarget {
  static last: FakeSocket
  CONNECTING = 0
  OPEN = 1
  readyState = 0
  sent: any[] = []
  onopen: () => void = () => {}
  constructor() {
    super()
    FakeSocket.last = this
    this.addEventListener('open', () => this.onopen())
  }
  send(s: string) { this.sent.push(JSON.parse(s)) }
  close() {}
}
afterEach(() => { vi.unstubAllGlobals() })

test('a message waits for the connection, and is refused once it is gone', () => {
  vi.stubGlobal('WebSocket', FakeSocket)
  const video = Object.assign(new EventTarget(), { currentTime: 0 }) as unknown as HTMLVideoElement
  const player = attachPlayer({ video, src: '', role: 'host', wsURL: 'ws://x' })
  const ws = FakeSocket.last
  const chats = () => ws.sent.filter((m) => m.type === 'danmaku')

  expect(player.sendDanmaku('early')).toBe(true)
  expect(ws.sent).toEqual([])
  ws.readyState = 1
  ws.dispatchEvent(new Event('open'))
  expect(ws.sent[0]).toEqual({ type: 'hello', role: 'host' })
  expect(chats()).toEqual([{ type: 'danmaku', text: 'early' }])

  ws.readyState = 3
  expect(player.sendDanmaku('late')).toBe(false)
  expect(chats()).toHaveLength(1)
  player.close()
})
