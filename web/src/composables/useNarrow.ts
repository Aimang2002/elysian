import { onBeforeUnmount, ref } from 'vue'

/** True on phone-width screens. */
export function useNarrow(query = '(max-width: 720px)') {
  const mql = typeof window !== 'undefined' ? window.matchMedia(query) : null
  const narrow = ref(mql?.matches ?? false)
  const onChange = (e: MediaQueryListEvent) => (narrow.value = e.matches)
  mql?.addEventListener('change', onChange)
  onBeforeUnmount(() => mql?.removeEventListener('change', onChange))
  return narrow
}
