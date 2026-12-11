/** Pan and zoom of a drawing inside a viewport: screen = world × k + (x, y). */
export interface View {
  x: number;
  y: number;
  k: number;
}

export const MIN_ZOOM = 0.3;
export const MAX_ZOOM = 2;

const clamp = (k: number) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, k));

/** fit scales the content to the viewport (never above 1×) and centers it. */
export function fit(contentW: number, contentH: number, viewW: number, viewH: number, pad = 24): View {
  if (contentW <= 0 || contentH <= 0 || viewW <= 0 || viewH <= 0) return { x: 0, y: 0, k: 1 };
  const k = clamp(Math.min(1, (viewW - 2 * pad) / contentW, (viewH - 2 * pad) / contentH));
  return { k, x: (viewW - contentW * k) / 2, y: (viewH - contentH * k) / 2 };
}

/** zoomAt scales by factor keeping the screen point (px, py) still. */
export function zoomAt(v: View, factor: number, px: number, py: number): View {
  const k = clamp(v.k * factor);
  const r = k / v.k;
  return { k, x: px - (px - v.x) * r, y: py - (py - v.y) * r };
}

/** centerOn moves the view so the world point (wx, wy) sits in the middle. */
export function centerOn(v: View, wx: number, wy: number, viewW: number, viewH: number): View {
  return { k: v.k, x: viewW / 2 - wx * v.k, y: viewH / 2 - wy * v.k };
}

/** visible is the world rectangle the viewport shows. */
export function visible(v: View, viewW: number, viewH: number): { x: number; y: number; w: number; h: number } {
  return { x: -v.x / v.k, y: -v.y / v.k, w: viewW / v.k, h: viewH / v.k };
}

/**
 * start is the first view of a drawing: fitted, but never below minK so
 * labels stay readable; content that is then too wide starts at its left edge.
 */
export function start(contentW: number, contentH: number, viewW: number, viewH: number, minK = 0.8, pad = 24): View {
  const f = fit(contentW, contentH, viewW, viewH, pad);
  if (f.k >= minK) return f;
  const k = minK;
  return { k, x: pad, y: (viewH - contentH * k) / 2 };
}
