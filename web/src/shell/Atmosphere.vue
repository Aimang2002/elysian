<script setup lang="ts">
// The background layer (design guide section 3): a grid faded out from the
// top, two slowly drifting glows and, on devices with a precise pointer, a
// spotlight that follows the pointer. It sits under the content, ignores
// the pointer and is hidden from assistive technology. Everything stands
// still under prefers-reduced-motion and the spotlight is not shown then.
import { onBeforeUnmount, onMounted, ref } from 'vue'

const spot = ref<HTMLElement | null>(null)
const spotOn = ref(false)

let frame = 0
let x = 0
let y = 0
let cleanup: (() => void) | null = null

function paint(): void {
  frame = 0
  // Move the spotlight to the pointer (CSS centres it with `translate`, so its
  // size can be relative). Only transform changes, so no layout happens while
  // the pointer moves.
  if (spot.value) spot.value.style.transform = `translate3d(${x}px, ${y}px, 0)`
}

onMounted(() => {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
  const fine = window.matchMedia('(pointer: fine)')
  const calm = window.matchMedia('(prefers-reduced-motion: reduce)')
  const enabled = () => fine.matches && !calm.matches

  const onMove = (e: PointerEvent): void => {
    if (e.pointerType === 'touch') return
    x = e.clientX
    y = e.clientY
    spotOn.value = true
    // Throttle to one transform per animation frame.
    if (!frame) frame = requestAnimationFrame(paint)
  }
  const onLeave = (): void => {
    spotOn.value = false
  }
  const attach = (): void => {
    window.addEventListener('pointermove', onMove, { passive: true })
    document.documentElement.addEventListener('pointerleave', onLeave)
  }
  const detach = (): void => {
    window.removeEventListener('pointermove', onMove)
    document.documentElement.removeEventListener('pointerleave', onLeave)
    if (frame) cancelAnimationFrame(frame)
    frame = 0
    spotOn.value = false
  }
  const onPref = (): void => {
    detach()
    if (enabled()) attach()
  }
  if (enabled()) attach()
  fine.addEventListener('change', onPref)
  calm.addEventListener('change', onPref)
  cleanup = () => {
    detach()
    fine.removeEventListener('change', onPref)
    calm.removeEventListener('change', onPref)
  }
})

onBeforeUnmount(() => cleanup?.())
</script>

<template>
  <div class="atmosphere" aria-hidden="true" data-atmosphere>
    <div class="grid" />
    <div class="glow glow-a" />
    <div class="glow glow-b" />
    <div ref="spot" class="spot" :class="{ on: spotOn }" data-spot />
  </div>
</template>

<style scoped>
.atmosphere {
  position: fixed;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  pointer-events: none;
}
.grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(var(--grid) 1px, transparent 1px),
    linear-gradient(90deg, var(--grid) 1px, transparent 1px);
  background-size: 2.25rem 2.25rem;
  -webkit-mask-image: radial-gradient(ellipse 110% 85% at 50% 0%, black 25%, transparent 90%);
  mask-image: radial-gradient(ellipse 110% 85% at 50% 0%, black 25%, transparent 90%);
}
.glow {
  position: absolute;
  border-radius: 50%;
  will-change: transform, opacity;
}
/* The glows scale with the window (vmax); the values are the old pixel sizes
   on a 1440px-wide desktop and, below, on a 390x844 phone. */
.glow-a {
  top: -19.44vmax;
  right: -11.11vmax;
  width: 62.5vmax;
  height: 52.78vmax;
  background: radial-gradient(closest-side, var(--glow-a), transparent);
  animation: drift-a 48s ease-in-out infinite alternate;
}
.glow-b {
  top: 29.17vmax;
  left: -18.06vmax;
  width: 56.94vmax;
  height: 47.22vmax;
  background: radial-gradient(closest-side, var(--glow-b), transparent);
  animation: drift-b 48s ease-in-out infinite alternate;
}
/* One 48 s cycle: at most 40px of travel (on a 1440px-wide window) and 20%
   of opacity. */
@keyframes drift-a {
  from {
    transform: translate3d(0, 0, 0);
    opacity: 1;
  }
  to {
    transform: translate3d(-2.78vmax, 1.94vmax, 0);
    opacity: 0.8;
  }
}
@keyframes drift-b {
  from {
    transform: translate3d(0, 0, 0);
    opacity: 0.8;
  }
  to {
    transform: translate3d(2.5vmax, -2.08vmax, 0);
    opacity: 1;
  }
}
.spot {
  position: absolute;
  top: 0;
  left: 0;
  width: 11.25rem;
  height: 11.25rem;
  translate: -50% -50%;
  border-radius: 50%;
  background: radial-gradient(closest-side, var(--spot), transparent);
  opacity: 0;
  transition: opacity 200ms ease-out;
  will-change: transform;
}
.spot.on {
  opacity: 1;
}
@media (max-width: 47.9375em) {
  .grid {
    background-size: 1.75rem 1.75rem;
    -webkit-mask-image: radial-gradient(ellipse 120% 60% at 50% 0%, black 25%, transparent 90%);
    mask-image: radial-gradient(ellipse 120% 60% at 50% 0%, black 25%, transparent 90%);
  }
  .glow-a {
    top: -23.7vmax;
    right: -21.33vmax;
    width: 54.5vmax;
    height: 49.76vmax;
  }
  .glow-b {
    top: 61.61vmax;
    left: -26.07vmax;
    width: 52.13vmax;
    height: 49.76vmax;
  }
}
@media (prefers-reduced-motion: reduce) {
  .glow {
    animation: none;
  }
  .spot {
    display: none;
  }
}
@media (pointer: coarse) {
  .spot {
    display: none;
  }
}
</style>
