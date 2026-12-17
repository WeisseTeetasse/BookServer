import { useLayoutEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { useFinishedInYear } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, bookHref, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import "./year.css";

// Every book finished this year (or last year) as a mosaic of covers, in the
// order they were finished. The covers shrink so the whole year fits.

type Opts = { which: "this" | "last" };

/** The largest cover width (2:3 covers, 6 px gaps) that fits n covers into w × h. */
function fit(n: number, w: number, h: number) {
  if (!n || !w || !h) return 0;
  let best = 0;
  for (let cols = 1; cols <= n; cols++) {
    const rows = Math.ceil(n / cols);
    const cw = Math.min((w - 6 * (cols - 1)) / cols, ((h - 6 * (rows - 1)) / rows) * (2 / 3));
    best = Math.max(best, cw);
  }
  return Math.floor(best);
}

function YearInCovers({ opts, arranging }: WidgetProps<Opts>) {
  const year = new Date().getFullYear() - (opts.which === "last" ? 1 : 0);
  const q = useFinishedInYear(year);
  const { data, isPending } = q;
  const items = data?.items ?? [];
  const box = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setSize({ w: el.clientWidth, h: el.clientHeight }));
    ro.observe(el);
    return () => ro.disconnect();
  }, [items.length > 0]);
  const cw = Math.min(fit(items.length, size.w, size.h), 160);

  return (
    <>
      <WidgetHeader icon="grid" title={`${year} in covers`}>
        {items.length > 0 && (
          <span className="yc-n">
            {items.length} book{items.length === 1 ? "" : "s"}
          </span>
        )}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : items.length === 0 ? (
        <WidgetEmpty icon="grid" title="No finished books yet">
          Books you finish in {year} gather here.
        </WidgetEmpty>
      ) : (
        <div ref={box} className="yc" style={{ ["--cw" as string]: `${cw}px` }}>
          {items.map((f) => (
            <Link
              key={f.book.id}
              to={bookHref(f.book.id)}
              className="yc-b"
              tabIndex={arranging ? -1 : 0}
              title={`${f.book.title} · finished ${new Date(f.finishedAt).toLocaleDateString(undefined, { day: "numeric", month: "long" })}`}
            >
              <BookCover book={f.book} />
            </Link>
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget<Opts>({
  type: "year",
  name: "Year in covers",
  desc: "Every book you finished this year, as a wall of covers",
  icon: "grid",
  size: { w: 8, h: 4 },
  multi: true,
  defaults: { which: "this" },
  choices: [
    {
      key: "which",
      label: "Year",
      choices: [
        { value: "this", label: "This year" },
        { value: "last", label: "Last year" },
      ],
    },
  ],
  title: (o) => (o.which === "last" ? "Last year in covers" : "Year in covers"),
  Component: YearInCovers,
});
