// A <video> goes up to 100%; beyond that its sound has to pass through an amplifier.
export const MAX_LEVEL = 3

// volumeOf controls how loud video is, from 0 to MAX_LEVEL. The amplifier is only added
// when it is first needed, as the sound can't be taken out of it again. Call set from a
// click or key press: browsers don't let a page start one by itself.
export function volumeOf(video: HTMLVideoElement) {
  let ctx: AudioContext | undefined
  let gain: GainNode | undefined

  function amplify(by: number) {
    if (!ctx) {
      ctx = new AudioContext()
      gain = ctx.createGain()
      // Flattens the peaks that would otherwise crackle. The threshold is this high
      // because the node also makes everything louder to make up for a lower one.
      const limiter = new DynamicsCompressorNode(ctx, { threshold: -1, knee: 0, ratio: 20, attack: 0.001, release: 0.1 })
      ctx.createMediaElementSource(video).connect(gain).connect(limiter).connect(ctx.destination)
    }
    gain!.gain.value = by
    ctx.resume().catch(() => {})
  }

  return {
    level: () => (video.muted ? 0 : video.volume * (gain?.gain.value ?? 1)),
    set(level: number) {
      video.muted = false
      video.volume = Math.min(level, 1)
      if (level > 1 || ctx) amplify(Math.max(level, 1))
    },
    close: () => { ctx?.close().catch(() => {}) },
  }
}
