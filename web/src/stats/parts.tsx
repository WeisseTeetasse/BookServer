// Building blocks of the Stats pages.
import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link, NavLink, useLocation, useNavigate, useSearchParams } from "react-router";
import type { UseQueryResult } from "@tanstack/react-query";
import { failed } from "../api/queryClient";
import { useSetListened, type StatsBook } from "../api/stats";
import { Icon } from "../library/icons";
import { Cover, LoadFailed } from "../library/parts";
import { useAhead, yearIn } from "./ahead";
import { count, num, title, yearOf } from "./format";

/**
 * The width an element has, for charts drawn to fit it. 0 until it is
 * measured, which is before anything is painted: the chart waits for it, or
 * it would draw all its covers twice.
 */
export function useWidth<T extends HTMLElement>(fallback = 1000) {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setWidth((was) => el.clientWidth || was || fallback);
    read();
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, [fallback]);
  return [ref, width] as const;
}

export type Books = Record<string, StatsBook>;
export const byKey = (books: StatsBook[]): Books => Object.fromEntries(books.map((b) => [b.key, b]));

export function Headphones({ size = 13 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M4 15v-2a8 8 0 0 1 16 0v2M4 15h3v5H4zM20 15h-3v5h3z" />
    </svg>
  );
}

/** What a book adds in pages, in words. */
export const pagesText = (b: StatsBook) => (b.listened ? "listened" : b.pages ? `${b.pages.toLocaleString("en-US")} pages` : "pages unknown");

/**
 * A cover that leads to the book; one only on Hardcover has no page here.
 * `many`: one of up to hundreds, none wider than 48 points, with the small picture.
 */
export function Bk({ b, w, style, full, plain, many, note }: { b: StatsBook; w?: number; style?: CSSProperties; full?: boolean; plain?: boolean; many?: boolean; note?: string }) {
  const url = many && b.bookId && b.coverUrl ? `${b.coverUrl}&size=small` : b.coverUrl;
  const inner = (
    <>
      <Cover url={url} color={b.coverColor} title={title(b.title)} full={full && !!b.bookId} />
      {b.listened && (w === undefined || w >= 28) && (
        <span className="sx-ear">
          <Headphones size={w && w > 90 ? 16 : w && w < 50 ? 9 : 12} />
        </span>
      )}
    </>
  );
  const props = { className: "sx-bk", style: { ...(w ? { width: w } : undefined), ...style }, title: `${b.title}${note ? `, ${note}` : b.listened ? ", listened" : ""}` };
  if (plain) return <span {...props}>{inner}</span>;
  if (!b.bookId) return <span {...props} role="img" aria-label={b.title}>{inner}</span>;
  return (
    <Link {...props} to={`/books/${b.bookId}`} aria-label={b.title}>
      {inner}
    </Link>
  );
}

/** The book's title, a link where the book has a page. */
export function Title({ b }: { b: StatsBook }) {
  return b.bookId ? (
    <Link className="sx-title" to={`/books/${b.bookId}`} title={b.title}>
      {title(b.title)}
    </Link>
  ) : (
    <span className="sx-title" title={`${b.title} (only on Hardcover)`}>
      {title(b.title)}
    </span>
  );
}

export function Stars({ value }: { value?: number }) {
  if (!value) return null;
  return (
    <span className="sx-stars" role="img" aria-label={`${value} stars`} style={{ ["--r" as string]: `${(value / 5) * 100}%` }}>
      ★★★★★
    </span>
  );
}

/** Whether the book was listened to; the server's guess can be wrong. */
export function ListenedToggle({ b }: { b: StatsBook }) {
  const set = useSetListened();
  const on = set.isPending ? set.variables.listened : b.listened;
  return (
    <button
      type="button"
      className="sx-listen"
      aria-pressed={on}
      aria-label={`Listened to ${b.title}`}
      title={on ? (b.listenedBy === "guess" ? "Looks like an audiobook: hardly any reading was logged. Click if you read it." : "Listened. Click if you read it.") : "Click if you listened to it"}
      disabled={set.isPending}
      onClick={() => set.mutate({ bookId: b.bookId, hardcoverBookId: b.hardcoverBookId, listened: !b.listened })}
    >
      <Headphones size={14} />
    </button>
  );
}

export function Card({ title: t, sub, className, children }: { title: ReactNode; sub?: ReactNode; className?: string; children: ReactNode }) {
  return (
    <section className={`sx-card ${className ?? ""}`}>
      <h2>{t}</h2>
      {sub && <p className="sx-sub">{sub}</p>}
      {children}
    </section>
  );
}

export function Figure({ v, children }: { v: ReactNode; children: ReactNode }) {
  return (
    <div>
      <div className="sx-big">{v}</div>
      <span className="sx-k">{children}</span>
    </div>
  );
}

const TABS = [
  { to: "/stats", label: "Month", by: "month" },
  { to: "/stats/recap", label: "Recap", by: "month" },
  { to: "/stats/year", label: "Year", by: "year" },
  { to: "/stats/habits", label: "Habits", by: "year" },
  { to: "/stats/books", label: "Books", by: "year" },
  { to: "/stats/taste", label: "Taste", by: "year" },
  { to: "/stats/goal", label: "Goal", by: "year" },
] as const;

/** The section's pages. The period stays when the next page has one like it. */
function Tabs() {
  const [params] = useSearchParams();
  const { pathname } = useLocation();
  const ahead = useAhead();
  const ref = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const nav = ref.current;
    const on = nav?.querySelector<HTMLElement>(".active");
    if (nav && on) nav.scrollLeft = on.offsetLeft - (nav.clientWidth - on.offsetWidth) / 2;
  }, [pathname]);
  const month = params.get("month");
  const year = params.get("year") ?? (month ? String(yearOf(month)) : null);
  return (
    <nav className="sx-seg glass sx-tabs" aria-label="Stats pages" ref={ref}>
      {TABS.map((t) => {
        const search = t.by === "month" ? (month ? `?month=${month}` : "") : year ? `?year=${year}` : "";
        return (
          <NavLink key={t.to} to={{ pathname: t.to, search }} end {...ahead(search, t.to)}>
            {t.label}
          </NavLink>
        );
      })}
    </nav>
  );
}

export function Head({ children, small, scope, prev, next }: { children: ReactNode; small?: ReactNode; scope?: ReactNode; prev?: string | null; next?: string | null }) {
  const ahead = useAhead();
  const arrow = (month: string | null | undefined, icon: "left" | "right", label: string) =>
    month === undefined ? null : month ? (
      <Link className="sx-arrow glass" to={{ search: `?month=${month}` }} aria-label={label} replace {...ahead(`?month=${month}`)}>
        <Icon name={icon} size={18} stroke={2.2} />
      </Link>
    ) : (
      <span className="sx-arrow glass off" aria-hidden="true">
        <Icon name={icon} size={18} stroke={2.2} />
      </span>
    );
  return (
    <header className="sx-head">
      <div className="sx-name">
        {arrow(prev, "left", "Month before")}
        <h1>
          {children}
          {small && <small>{small}</small>}
        </h1>
        {arrow(next, "right", "Month after")}
      </div>
      {scope}
      <span className="grow" />
      <Tabs />
    </header>
  );
}

/** How many years get a button of their own; the others are in a list. */
const YEARS_SHOWN = 3;

/** Picks a year (`?year=`); 0 is all years. */
export function Years({ years, at, all }: { years: number[]; at: number; all?: boolean }) {
  const go = useNavigate();
  const ahead = useAhead();
  const near = years.slice(0, YEARS_SHOWN);
  const far = years.slice(YEARS_SHOWN);
  const old = far.includes(at);
  return (
    <div className="sx-seg glass sx-years" role="group" aria-label="Year">
      {near.map((y) => (
        <Link key={y} className={y === at ? "active" : ""} aria-current={y === at || undefined} to={{ search: `?year=${y}` }} replace {...ahead(`?year=${y}`)}>
          {y}
        </Link>
      ))}
      {far.length > 0 && (
        <select className={old ? "active" : ""} aria-label="Earlier years" value={old ? at : ""} onChange={(e) => void go({ search: `?year=${e.target.value}` }, { replace: true })}>
          {!old && <option value="">Earlier</option>}
          {far.map((y) => (
            <option key={y} value={y}>
              {y}
            </option>
          ))}
        </select>
      )}
      {all && (
        <Link className={at === 0 ? "active" : ""} aria-current={at === 0 || undefined} to={{ search: "?year=0" }} replace {...ahead("?year=0")}>
          All years
        </Link>
      )}
    </div>
  );
}

/** The year asked for in the address; undefined: this year. */
export function useYear(): number | undefined {
  return yearIn(useSearchParams()[0]);
}

/** The answer of a page's query, or what stands in for it. */
export function Loaded<T>({ q, name, children }: { q: UseQueryResult<T>; name: string; children: (data: T) => ReactNode }) {
  if (q.data !== undefined && !(q.isError && q.isPlaceholderData)) return <div className={`sx ${q.isPlaceholderData ? "sx-old" : ""}`}>{children(q.data)}</div>;
  return (
    <div className="sx">
      <Head>{name}</Head>
      {failed(q) || q.isError ? (
        <LoadFailed what="the stats" error={q.error} retry={q.refetch} />
      ) : (
        <div className="sx-loading" aria-busy="true" aria-label="Loading">
          <i />
          <i />
        </div>
      )}
    </div>
  );
}

export function Nothing({ children }: { children: ReactNode }) {
  return <p className="sx-none">{children}</p>;
}

/** Logged and estimated pages in words, never as one exact number. */
export const pagesOf = (d: { pages: number; estimatedPages: number }) =>
  d.estimatedPages === 0 ? count(d.pages, "page") : d.pages === 0 ? `about ${count(d.estimatedPages, "page")}` : `${count(d.pages, "page")}, plus about ${num(d.estimatedPages)} estimated`;

/** Pages per day of one month as bars, with the books finished standing on them. */
export function DayBars({ days, finished, tall }: { days: { day: string; pages: number; estimatedPages: number }[]; finished?: (day: string) => StatsBook[]; tall?: boolean }) {
  const top = Math.max(1, ...days.map((d) => d.pages + d.estimatedPages));
  const best = days.reduce((a, b) => (b.pages > a.pages ? b : a), days[0]);
  const height = (n: number) => `calc(var(--bar) * ${(n / top).toFixed(3)})`;
  return (
    <div className={`sx-days ${tall ? "tall" : ""}`} style={{ ["--n" as string]: days.length }}>
      {days.map((d) => {
        const all = d.pages + d.estimatedPages;
        const done = finished?.(d.day).slice(0, 3) ?? [];
        return (
          <div key={d.day} title={`${Number(d.day.slice(8))}: ${pagesOf(d)}`}>
            {done.map((b) => (
              <Bk key={b.key} b={b} />
            ))}
            {/* The estimated part stands pale on the logged one. */}
            {d.estimatedPages > 0 && <i className={d.pages > 0 ? "est top" : "est"} style={{ height: height(d.estimatedPages) }} />}
            {(d.pages > 0 || all === 0) && <i className={`${d === best && d.pages > 0 ? "on" : ""} ${d.estimatedPages > 0 ? "under" : ""}`} style={{ height: height(d.pages) }} />}
            <span>{Number(d.day.slice(8))}</span>
          </div>
        );
      })}
    </div>
  );
}
