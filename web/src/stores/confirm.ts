import { defineStore } from 'pinia'
import { ref } from 'vue'

/** The type-the-name confirmation for protected units (HTTP 428). */
export const useConfirmStore = defineStore('confirm', () => {
  const open = ref(false)
  const required = ref<string[]>([])
  let resolver: ((v: string | null) => void) | null = null

  function ask(names: string[]): Promise<string | null> {
    resolver?.(null)
    required.value = names
    open.value = true
    return new Promise((resolve) => (resolver = resolve))
  }

  function answer(value: string | null): void {
    open.value = false
    resolver?.(value)
    resolver = null
  }

  return { open, required, ask, answer }
})
