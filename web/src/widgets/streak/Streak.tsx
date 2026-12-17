import { useMemo } from "react";
import { useReadingStreak, type ReadingDay } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import { shortDay } from "../shared-time";
import "./streak.css";

// A calendar of the days you read (Kobo, web progress and the Hardcover
// journal), a column per week, newest on the right; older weeks fall off the
// left edge when the widget is narrow. Darker means more pages.

const WEEKS = 53;

function iso(d: Date) {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

function level(d: ReadingDay | undefined, top: number) {
  if (!d) return 0;
  if (!d.pages) return 1; // read, page count unknown
  return Math.min(4, 1 + Math.ceil((d.pages / top) * 3));
}

function Streak(_: WidgetProps) {
  const q = useReadingStreak(WEEKS);
  const { data, isPending } = q;
  const weeks = useMemo(() => {
    if (!data) return [];
    const byDay = new Map(data.days.map((d) => [d.day, d]));
    const top = Math.max(1, ...data.days.map((d) => d.pages));
    const [y, m, dd] = data.from.split("-").map(Number);
    const start = new Date(y, m - 1, dd);
    const out: { key: string; cells: { day: string; lvl: number; tip: string; future: boolean }[] }[] = [];
    for (let w = 0; w < WEEKS; w++) {
      const cells = [];
      for (let k = 0; k < 7; k++) {
        const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + w * 7 + k);
        const day = iso(d);
        const r = byDay.get(day);
        const what = r
          ? [r.pages && `${r.pages} pages`, r.minutes && `${r.minutes} min`, !r.pages && !r.minutes && "read"].filter(Boolean).join(", ")
          : "no reading";
        cells.push({ day, lvl: level(r, top), tip: `${shortDay(day, true)}: ${what}`, future: day > data.to });
      }
      out.push({ key: cells[0].day, cells });
    }
    return out;
  }, [data]);

  return (
    <>
      <WidgetHeader icon="flame" title="Reading streak">
        {data && (
          <span className="sk-now">
            <b>{data.current}</b> day{data.current === 1 ? "" : "s"}
          </span>
        )}
      </WidgetHeader>
      {failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : isPending || !data ? (
        <WidgetLoading />
      ) : (
        <>
          <div className="sk-cal" role="img" aria-label={`Reading calendar, current streak ${data.current} days, longest ${data.longest}`}>
            {weeks.map((w) => (
              <div key={w.key} className="sk-week">
                {w.cells.map((c) => (
                  <i key={c.day} className={`sk-d l${c.lvl} ${c.future ? "fut" : ""}`} title={c.future ? undefined : c.tip} />
                ))}
              </div>
            ))}
          </div>
          <div className="sk-foot">
            <span>Longest: {data.longest} day{data.longest === 1 ? "" : "s"}</span>
            <span>{data.days.length} reading days in the last year</span>
            <span className="sk-key" aria-hidden="true">
              Less <i className="sk-d l0" /> <i className="sk-d l1" /> <i className="sk-d l2" /> <i className="sk-d l3" /> <i className="sk-d l4" /> More
            </span>
          </div>
        </>
      )}
    </>
  );
}

export default defineWidget({
  type: "streak",
  name: "Reading streak",
  desc: "A calendar of the days you read, and your current run",
  icon: "flame",
  size: { w: 8, h: 4 },
  Component: Streak,
});
