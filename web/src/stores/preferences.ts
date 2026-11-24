import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

export type ThemeChoice = 'system' | 'light' | 'dark'

const KEY = 'ops.theme'

function read(): ThemeChoice {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    // storage unavailable
  }
  return 'system'
}

/** Per-browser UI preferences (not server state). */
export const usePreferencesStore = defineStore('preferences', () => {
  const theme = ref<ThemeChoice>(typeof localStorage === 'undefined' ? 'system' : read())
  watch(theme, (v) => {
    try {
      localStorage.setItem(KEY, v)
    } catch {
      // storage unavailable
    }
  })
  function cycleTheme(): void {
    theme.value = theme.value === 'system' ? 'light' : theme.value === 'light' ? 'dark' : 'system'
  }
  return { theme, cycleTheme }
})
