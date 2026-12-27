import { useBridge } from './useBridge'

// useJoinParty joins a Watch Party and goes to it. joining is the host of the one
// being joined.
export function useJoinParty() {
  const bridge = useBridge()
  const toast = useToast()
  const joining = ref('')
  async function join(host: string, contentId: string) {
    joining.value = host
    try {
      await bridge.joinParty(host, contentId)
      await navigateTo(`/watch/${host}/${contentId}`)
    } catch {
      toast.add({ title: 'Could not join the party', description: 'It may have just ended.', icon: 'i-lucide-triangle-alert', color: 'error' })
    } finally {
      joining.value = ''
    }
  }
  return { joining, join }
}
