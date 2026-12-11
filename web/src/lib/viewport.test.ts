import { describe, expect, it } from "vitest";
import { centerOn, fit, MAX_ZOOM, MIN_ZOOM, start, visible, zoomAt } from "./viewport";

describe("viewport", () => {
  it("fits large content down and never scales small content up", () => {
    const big = fit(2000, 200, 1000, 400, 0);
    expect(big.k).toBe(0.5);
    expect(big.x).toBe(0);
    expect(big.y).toBe(150);
    expect(fit(100, 100, 1000, 400).k).toBe(1);
  });

  it("keeps the point under the cursor still while zooming", () => {
    const v = zoomAt({ x: 10, y: 20, k: 1 }, 2, 110, 120);
    // world point under (110, 120) before: (100, 100); after it must map back to (110, 120)
    expect(100 * v.k + v.x).toBe(110);
    expect(100 * v.k + v.y).toBe(120);
  });

  it("clamps zoom", () => {
    expect(zoomAt({ x: 0, y: 0, k: 1 }, 100, 0, 0).k).toBe(MAX_ZOOM);
    expect(zoomAt({ x: 0, y: 0, k: 1 }, 0.001, 0, 0).k).toBe(MIN_ZOOM);
  });

  it("centers a world point and reports the visible rectangle", () => {
    const v = centerOn({ x: 0, y: 0, k: 2 }, 50, 75, 400, 200);
    expect(visible(v, 400, 200)).toEqual({ x: -50, y: 25, w: 200, h: 100 });
  });

  it("starts readable: wide drawings keep a minimum zoom and begin at the left", () => {
    expect(start(2000, 100, 1000, 400, 0.8, 20)).toEqual({ k: 0.8, x: 20, y: 160 });
    expect(start(500, 100, 1000, 400)).toEqual(fit(500, 100, 1000, 400));
  });
});
