import { onBeforeUnmount, onMounted, ref } from 'vue'

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

/** Local time as HH:MM:SS. */
export function formatClock(d: Date): string {
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** A ticking HH:MM:SS clock, updated every second while the component is mounted. */
export function useClock() {
  const text = ref(formatClock(new Date()))
  let timer: ReturnType<typeof setInterval> | null = null
  onMounted(() => {
    text.value = formatClock(new Date())
    timer = setInterval(() => (text.value = formatClock(new Date())), 1000)
  })
  onBeforeUnmount(() => {
    if (timer) clearInterval(timer)
  })
  return text
}
