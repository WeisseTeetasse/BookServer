// Small building blocks shared by the library views.
import { memo, useLayoutEffect, useRef, useState, type CSSProperties, type HTMLAttributes, type MouseEvent, type ReactNode } from "react";
import { Link } from "react-router";
import { absoluteUrl, type BookSummary } from "../api/client";
import type { CoverRef, ReadingStatus } from "../api/library";
import { gone, reason, sentence } from "../api/queryClient";
import { STATUS_LABEL } from "../api/status";
import { Icon, type IconName } from "./icons";

export const STATUS: { key: ReadingStatus; label: string; icon: IconName }[] = [
  { key: "want", label: STATUS_LABEL.want, icon: "bookmark" },
  { key: "reading", label: STATUS_LABEL.reading, icon: "book" },
  { key: "read", label: STATUS_LABEL.read, icon: "check" },
  { key: "dnf", label: STATUS_LABEL.dnf, icon: "pause" },
];
export const statusLabel = (s: ReadingStatus) => STATUS.find((x) => x.key === s)?.label ?? s;

/** A cover image over its dominant colour; fades in when loaded. */
export const Cover = memo(function Cover({
  url,
  color,
  title,
  full,
  className,
  style,
}: {
  url?: string;
  color?: string;
  title?: string;
  full?: boolean;
  className?: string;
  style?: CSSProperties;
}) {
  const [loaded, setLoaded] = useState(false);
  const src = url ? absoluteUrl(full ? `${url}${url.includes("?") ? "&" : "?"}size=full` : url) : undefined;
  return (
    <span className={`cv ${className ?? ""}`} style={{ ...style, ["--cc" as string]: color ?? undefined }}>
      {src ? (
        <img
          key={src}
          src={src}
          alt=""
          decoding="async"
          loading={full ? "eager" : "lazy"}
          draggable={false}
          className={loaded ? "on" : ""}
          onLoad={() => setLoaded(true)}
        />
      ) : (
        <span className="cv-title">{title}</span>
      )}
    </span>
  );
});

export const authorsText = (b: { authors: { name: string }[] }) => b.authors.map((a) => a.name).join(", ");

/** Optional extras for a tile: selection (multi-select) and drag to reorder (shelves). */
export type TileExtras = {
  selected?: boolean;
  /** When set, a click selects instead of opening the book. */
  onSelect?: (e: MouseEvent) => void;
  drag?: HTMLAttributes<HTMLElement> & { draggable?: boolean };
  className?: string;
};

/** One book in the cover grid. */
export const BookTile = memo(function BookTile({ book, x }: { book: BookSummary; x?: TileExtras }) {
  return (
    <Link
      className={`tile ${x?.onSelect ? "selecting" : ""} ${x?.selected ? "selected" : ""} ${x?.className ?? ""}`}
      to={`/books/${book.id}`}
      title={`${book.title}, ${authorsText(book)}`}
      aria-pressed={x?.onSelect ? !!x.selected : undefined}
      onClick={
        x?.onSelect
          ? (e) => {
              e.preventDefault();
              x.onSelect!(e);
            }
          : undefined
      }
      {...x?.drag}
    >
      <span className="tile-cv">
        {x?.onSelect && (
          <span className="tick" aria-hidden="true">
            {x.selected && <Icon name="check" size={13} stroke={3} />}
          </span>
        )}
        <Cover url={book.coverUrl} color={book.coverColor} title={book.title} />
        {book.status === "read" && (
          <span className="flag ok" title={STATUS_LABEL.read}>
            <Icon name="check" size={12} stroke={3} />
          </span>
        )}
        {book.status === "dnf" && <span className="flag">DNF</span>}
        {book.status === "reading" && (
          <span className="pg" title={`${Math.round((book.progress ?? 0) * 100)} %`}>
            <i style={{ transform: `scaleX(${book.progress ?? 0})` }} />
          </span>
        )}
      </span>
      <b>{book.title}</b>
      <small>{book.series ? `${book.series.name}${book.series.index != null ? ` · ${fmtIndex(book.series.index)}` : ""}` : authorsText(book)}</small>
    </Link>
  );
});

/** A tile whose page failed to load. With onRetry, it says so and offers to try again. */
export function TileFailed({ onRetry }: { onRetry?: () => void }) {
  return (
    <span className="tile sk failed" role={onRetry ? "alert" : undefined} aria-hidden={onRetry ? undefined : true}>
      <span className="tile-cv">
        <span className="cv">
          {onRetry && (
            <span className="tile-err">
              <b>Couldn’t load these books</b>
              <button type="button" onClick={onRetry}>
                Try again
              </button>
            </span>
          )}
        </span>
      </span>
    </span>
  );
}

export function TileSkeleton({ color }: { color?: string }) {
  return (
    <span className="tile sk" aria-hidden="true">
      <span className="tile-cv">
        <span className="cv" style={{ ["--cc" as string]: color }} />
      </span>
      <b />
      <small />
    </span>
  );
}

/** A place in a series: 2, 2.5, 1.75. */
export const fmtIndex = (i: number) => String(Math.round(i * 100) / 100);

/** Up to four covers fanned out, for author and series tiles. */
export function CoverFan({ covers, size = "md" }: { covers: CoverRef[]; size?: "md" | "lg" }) {
  const shown = covers.slice(0, 4);
  return (
    <span className={`fan fan-${size} n${Math.max(shown.length, 1)}`}>
      {shown.length === 0 && <span className="cv" />}
      {shown.map((c, i) => (
        <Cover key={c.bookId} url={c.url} color={c.color} style={{ ["--i" as string]: i }} />
      ))}
    </span>
  );
}

/** Segmented control. */
export function Seg<T extends string>({
  value,
  options,
  onChange,
  label,
}: {
  value: T;
  options: { value: T; label: ReactNode; count?: number }[];
  onChange: (v: T) => void;
  label: string;
}) {
  return (
    <div className="seg" role="radiogroup" aria-label={label}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={o.value === value}
          className={o.value === value ? "on" : ""}
          onClick={() => onChange(o.value)}
        >
          {o.label}
          {o.count !== undefined && <span className="n">{o.count.toLocaleString()}</span>}
        </button>
      ))}
    </div>
  );
}

/** Watches an element's content width. */
export function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const [w, setW] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    setW(el.clientWidth);
    const ro = new ResizeObserver(([e]) => setW(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, w] as const;
}

export function Empty({ icon, title, children }: { icon: IconName; title: string; children?: ReactNode }) {
  return (
    <div className="lib-empty">
      <Icon name={icon} size={30} stroke={1.6} />
      <b>{title}</b>
      {children && <small>{children}</small>}
    </div>
  );
}

/** Something could not be loaded and there is nothing older to show. */
export function LoadFailed({ what, error, retry }: { what: string; error: unknown; retry: () => unknown }) {
  return (
    <Empty icon="alert" title={`${what} could not be loaded`}>
      {sentence(reason(error))}{" "}
      <button type="button" className="lnk" onClick={() => void retry()}>
        Try again
      </button>
    </Empty>
  );
}

/** In place of a page whose book, author, series or shelf is `missing`: `title` and `children` only if the server says it is not there. */
export function Missing({
  q,
  what,
  icon,
  title,
  children,
}: {
  q: { error: unknown; refetch: () => unknown };
  what: string;
  icon: IconName;
  title: string;
  children: ReactNode;
}) {
  if (!gone(q.error)) return <LoadFailed what={what} error={q.error} retry={q.refetch} />;
  return (
    <Empty icon={icon} title={title}>
      {children}
    </Empty>
  );
}

/** "German" for "de". */
export function languageName(code: string): string {
  try {
    return new Intl.DisplayNames(["en"], { type: "language" }).of(code) ?? code.toUpperCase();
  } catch {
    return code.toUpperCase();
  }
}

/**
 * A book's accent, on its page and on Home: the most colourful cover colour that is dark enough to
 * carry white text, else the dominant colour darkened.
 */
export function tintOf(b: Pick<BookSummary, "coverPalette" | "coverColor">): string {
  const cands = [...(b.coverPalette ?? []), b.coverColor].filter((c): c is string => !!c && /^#[0-9a-f]{6}$/i.test(c));
  let best: { h: number; s: number; l: number; score: number } | undefined;
  for (const [i, c] of cands.entries()) {
    const [r, g, bl] = [1, 3, 5].map((k) => parseInt(c.slice(k, k + 2), 16) / 255);
    const mx = Math.max(r, g, bl);
    const mn = Math.min(r, g, bl);
    const lum = 0.2126 * r + 0.7152 * g + 0.0722 * bl;
    if (lum > 0.85 || lum < 0.04) continue; // near white or black: no accent
    // The most colourful swatch wins; earlier (more dominant) swatches a little ahead.
    const score = (mx - mn) * (1 - i * 0.04);
    if (best && score <= best.score) continue;
    const l = (mx + mn) / 2;
    const d = mx - mn;
    const s = d === 0 ? 0 : d / (1 - Math.abs(2 * l - 1));
    const h = d === 0 ? 0 : mx === r ? 60 * (((g - bl) / d) % 6) : mx === g ? 60 * ((bl - r) / d + 2) : 60 * ((r - g) / d + 4);
    best = { h: (h + 360) % 360, s, l, score };
  }
  if (!best || best.score < 0.06) return "#5d594f";
  // Keep the cover's hue and colour, at a lightness that reads as text on paper.
  const l = Math.min(Math.max(best.l, 0.3), 0.42);
  const s = Math.min(best.s, 0.75);
  return `hsl(${Math.round(best.h)} ${Math.round(s * 100)}% ${Math.round(l * 100)}%)`;
}
