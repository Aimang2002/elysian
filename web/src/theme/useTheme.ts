// Night / day (design guide section 4). The first visit follows the
// system; once the user toggles, the choice is stored in this browser and
// the system no longer decides. The result is mirrored on <html data-theme>,
// which tokens.css reads. The inline script in index.html sets the same
// attribute before the app loads, so the page never flashes the other
// theme; it must stay in step with `resolve` below.
import { computed, ref, watchEffect } from 'vue'

import type { ThemeMode } from '@/styles/theme'

export type { ThemeMode }

export const THEME_KEY = 'ops.theme'

function stored(): ThemeMode | null {
  try {
    const v = localStorage.getItem(THEME_KEY)
    return v === 'dark' || v === 'light' ? v : null
  } catch {
    return null // storage unavailable (private mode, blocked)
  }
}

function system(): ThemeMode {
  return typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-color-scheme: light)').matches
    ? 'light'
    : 'dark'
}

/** The theme to show: the stored choice, else the system's. */
export function resolve(): ThemeMode {
  return stored() ?? system()
}

const mode = ref<ThemeMode>(resolve())
const chosen = ref(stored() !== null)
let started = false

function apply(m: ThemeMode): void {
  if (typeof document !== 'undefined') document.documentElement.setAttribute('data-theme', m)
}

/** Starts mirroring the theme to <html> and following the system until the user chooses. Idempotent. */
function start(): void {
  if (started) return
  started = true
  watchEffect(() => apply(mode.value), { flush: 'sync' })
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    window.matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => {
      if (!chosen.value) mode.value = system()
    })
  }
}

/** Test hook: forget the module state and read the browser again. */
export function resetThemeForTests(): void {
  mode.value = resolve()
  chosen.value = stored() !== null
}

export function useTheme() {
  start()
  function set(next: ThemeMode): void {
    mode.value = next
    chosen.value = true
    try {
      localStorage.setItem(THEME_KEY, next)
    } catch {
      // The choice still applies for this page view.
    }
  }
  function toggle(): void {
    set(mode.value === 'dark' ? 'light' : 'dark')
  }
  return { mode, isDark: computed(() => mode.value === 'dark'), chosen, set, toggle }
}
