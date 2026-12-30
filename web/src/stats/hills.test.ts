import { describe, expect, it } from "vitest";
import { heightAt, hillPath, placeSigns, type Point } from "./hills";

const line: Point[] = [[0, 100], [50, 20], [100, 80]];

describe("the hills of the year", () => {
  it("goes through its points and stays between them", () => {
    expect(hillPath(line)).toBe("M0.0 100.0C25.0 100.0 25.0 20.0 50.0 20.0C75.0 20.0 75.0 80.0 100.0 80.0");
    for (const [x, y] of line) expect(heightAt(line, x)).toBeCloseTo(y, 1);
    expect(heightAt(line, 25)).toBeCloseTo(60, 1);
    expect(heightAt(line, 500)).toBe(80);
  });

  it("puts signs above the hill without one covering another", () => {
    const w = 20;
    const signs = placeSigns([50, 50, 55, 90], line, w);
    const boxes = signs.map((s) => [s.x - w / 2, s.y - s.up - w * 1.5, s.x + w / 2, s.y - s.up]);
    signs.forEach((s) => expect(s.up).toBeGreaterThan(0));
    boxes.forEach((a, i) =>
      boxes.slice(i + 1).forEach((b) => expect(a[0] < b[2] && a[2] > b[0] && a[1] < b[3] && a[3] > b[1]).toBe(false)),
    );
    expect(signs[3].up).toBe(6); // on its own: right on the hill
  });
});
