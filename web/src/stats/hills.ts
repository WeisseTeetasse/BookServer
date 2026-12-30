// The shape of the year's hills and where the signs stand on them.
export type Point = [x: number, y: number];

/** A smooth line through the points, flat at each of them. */
export function hillPath(p: Point[]): string {
  let d = `M${p[0][0].toFixed(1)} ${p[0][1].toFixed(1)}`;
  for (let i = 1; i < p.length; i++) {
    const [a, b] = [p[i - 1], p[i]];
    const h = ((a[0] + b[0]) / 2).toFixed(1);
    d += `C${h} ${a[1].toFixed(1)} ${h} ${b[1].toFixed(1)} ${b[0].toFixed(1)} ${b[1].toFixed(1)}`;
  }
  return d;
}

/** The height of that line at x. */
export function heightAt(p: Point[], x: number): number {
  for (let i = 1; i < p.length; i++) {
    if (p[i][0] < x) continue;
    const [a, b] = [p[i - 1], p[i]];
    const t = (x - a[0]) / (b[0] - a[0]);
    let [lo, hi] = [0, 1];
    for (let k = 0; k < 20; k++) {
      const u = (lo + hi) / 2;
      const bx = 1.5 * u * (1 - u) * (1 - u) + 1.5 * u * u * (1 - u) + u * u * u;
      if (bx < t) lo = u;
      else hi = u;
    }
    return a[1] + (b[1] - a[1]) * (3 * lo * lo - 2 * lo * lo * lo);
  }
  return p[p.length - 1][1];
}

/** Signs with covers w wide: each as low as it can be without covering another. */
export function placeSigns(xs: number[], line: Point[], w: number): { x: number; y: number; up: number }[] {
  const taken: [number, number, number, number][] = [];
  const h = w * 1.5;
  return xs.map((x) => {
    const y = heightAt(line, x);
    for (let up = w * 0.3; ; up += 5) {
      const r: [number, number, number, number] = [x - w / 2 - 2, y - up - h - 2, x + w / 2 + 2, y - up + 2];
      if (taken.some((q) => q[0] < r[2] && q[2] > r[0] && q[1] < r[3] && q[3] > r[1])) continue;
      taken.push(r);
      return { x, y, up };
    }
  });
}
