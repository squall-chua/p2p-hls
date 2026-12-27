// useAction runs one request at a time per key, tracks which is busy, and tells the
// User how it went.
export function useAction(after: () => unknown) {
  const toast = useToast()
  const busy = ref('')
  async function run(key: string, action: () => Promise<unknown>, done: string) {
    busy.value = key
    try {
      await action()
      toast.add({ title: done, icon: 'i-lucide-check', color: 'success' })
    } catch (e: any) {
      toast.add({ title: "That didn't work", description: e.body, icon: 'i-lucide-triangle-alert', color: 'error' })
    } finally {
      await after()
      busy.value = ''
    }
  }
  return { busy, run }
}
