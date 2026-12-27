import { useBridge } from './useBridge'

// useRestart runs a change that makes the app restart in place, and loads the page
// again once it has.
export function useRestart() {
  const bridge = useBridge()
  const busy = ref('')
  const error = ref('')
  async function apply(key: string, change: () => Promise<unknown>, to = location.pathname) {
    error.value = ''
    busy.value = key
    try {
      const run = await bridge.run()
      await change()
      if (!(await bridge.untilRestarted(run))) throw { body: "The app isn't answering. Close it and open it again." }
      location.replace(to)
    } catch (e: any) {
      const why: string = e.body || "Couldn't save that. Try again."
      error.value = why.charAt(0).toUpperCase() + why.slice(1)
      busy.value = ''
    }
  }
  return { busy, error, apply }
}
