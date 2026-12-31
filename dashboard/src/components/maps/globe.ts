// How the globe moves: it turns slowly until someone uses it, and on a touch
// screen a sideways swipe spins it while an up or down swipe still scrolls
// the page. The mobile app's globe moves the same way.
import type { Map as MapLibreMap } from 'maplibre-gl';
import { PULSE_LAYER, markerRadius } from './mapStyle';

const TILE_SIZE = 512;
/** Share of the map the globe spans. Perspective draws it about a fifth smaller. */
const GLOBE_SIZE = 1.12;
const DEGREES_PER_SECOND = 5;
const FRAME_MS = 1000 / 30;
const PULSE_MS = 2200;
/** One full turn, then the globe rests, so an open page does not keep the GPU busy. */
const SPIN_MS = (360 / DEGREES_PER_SECOND) * 1000;

export function prefersReducedMotion(): boolean {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/** The zoom at which the whole globe fits a map of this size, at this latitude. */
export function wholeGlobeZoom(width: number, height: number, latitude: number): number {
  const diameter = Math.max(1, Math.min(width, height)) * GLOBE_SIZE;
  return Math.log2((diameter * Math.PI) / TILE_SIZE) + Math.log2(Math.cos((latitude * Math.PI) / 180));
}

export interface Spin {
  /** Holds the globe still, for a pointer that is over it, and lets it go on. */
  setPaused: (paused: boolean) => void;
  stop: () => void;
}

/** Turns the globe and pulses the circles until stopped or once around. */
export function startSpin(map: MapLibreMap, onEnd: () => void): Spin {
  let frame = 0;
  let last = performance.now();
  let elapsed = 0;
  let paused = false;
  let ended = false;

  const setPulse = (progress: number) => {
    if (!map.getLayer(PULSE_LAYER)) return;
    map.setPaintProperty(PULSE_LAYER, 'circle-radius', markerRadius(1 + progress * 1.6));
    map.setPaintProperty(PULSE_LAYER, 'circle-opacity', 0.5 * (1 - progress));
  };
  const stop = () => {
    if (ended) return;
    ended = true;
    cancelAnimationFrame(frame);
    setPulse(1);
    onEnd();
  };
  const step = (now: number) => {
    frame = requestAnimationFrame(step);
    const passed = now - last;
    if (passed < FRAME_MS) return;
    last = now;
    if (paused) return;
    // A page that was in the background must not jump ahead.
    const delta = Math.min(passed, 100);
    elapsed += delta;
    if (elapsed >= SPIN_MS) {
      stop();
      return;
    }
    const center = map.getCenter();
    map.jumpTo({ center: [center.lng + (DEGREES_PER_SECOND * delta) / 1000, center.lat] });
    setPulse((elapsed % PULSE_MS) / PULSE_MS);
  };

  frame = requestAnimationFrame(step);
  return {
    setPaused: (next) => {
      paused = next;
    },
    stop,
  };
}

/** Lets one finger spin the globe sideways. Returns a function that removes it. */
export function enableSwipe(map: MapLibreMap): () => void {
  const element = map.getCanvasContainer();
  let previous: { x: number; y: number } | null = null;
  let sideways = false;

  const onStart = (event: TouchEvent) => {
    sideways = false;
    previous = event.touches.length === 1 ? { x: event.touches[0].clientX, y: event.touches[0].clientY } : null;
  };
  const onMove = (event: TouchEvent) => {
    if (!previous || event.touches.length !== 1) return;
    const { clientX, clientY } = event.touches[0];
    const dx = clientX - previous.x;
    if (!sideways) {
      const dy = clientY - previous.y;
      if (Math.hypot(dx, dy) < 6) return;
      if (Math.abs(dx) <= Math.abs(dy)) {
        previous = null;
        return;
      }
      sideways = true;
    }
    previous = { x: clientX, y: clientY };
    const center = map.getCenter();
    const degreesPerPixel = 360 / (TILE_SIZE * 2 ** map.getZoom());
    map.jumpTo({ center: [center.lng - dx * degreesPerPixel, center.lat] });
  };

  element.addEventListener('touchstart', onStart, { passive: true });
  element.addEventListener('touchmove', onMove, { passive: true });
  return () => {
    element.removeEventListener('touchstart', onStart);
    element.removeEventListener('touchmove', onMove);
  };
}
