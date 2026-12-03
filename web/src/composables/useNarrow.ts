import { onBeforeUnmount, ref, type Ref } from 'vue'

/** True on phone-width screens. */
export function useNarrow(query = '(max-width: 45em)') {
  const mql = typeof window !== 'undefined' ? window.matchMedia(query) : null
  const narrow = ref(mql?.matches ?? false)
  const onChange = (e: MediaQueryListEvent) => (narrow.value = e.matches)
  mql?.addEventListener('change', onChange)
  onBeforeUnmount(() => mql?.removeEventListener('change', onChange))
  return narrow
}

let phoneRef: Ref<boolean> | null = null

/**
 * True below 768px (the phone layout). One shared value for the whole app, so
 * components that appear many times (every row of a list) do not each listen.
 */
export function usePhone(): Ref<boolean> {
  if (!phoneRef) {
    const mql =
      typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(max-width: 47.9375em)') : null
    phoneRef = ref(mql?.matches ?? false)
    mql?.addEventListener('change', (e) => {
      if (phoneRef) phoneRef.value = e.matches
    })
  }
  return phoneRef
}
