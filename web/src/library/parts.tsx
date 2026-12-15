// Small building blocks shared by the library views.
import { memo, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link } from "react-router";
import { absoluteUrl, type BookSummary } from "../api/client";
import type { CoverRef, ReadingStatus } from "../api/library";
import { Icon, type IconName } from "./icons";

export const STATUS: { key: ReadingStatus; label: string; icon: IconName }[] = [
  { key: "want", label: "Want to read", icon: "bookmark" },
  { key: "reading", label: "Reading", icon: "book" },
  { key: "read", label: "Finished", icon: "check" },
  { key: "dnf", label: "Set aside", icon: "pause" },
  { key: "unread", label: "Unread", icon: "circle" },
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

/** One book in the cover grid. */
export const BookTile = memo(function BookTile({ book }: { book: BookSummary }) {
  return (
    <Link className="tile" to={`/books/${book.id}`} title={`${book.title}, ${authorsText(book)}`}>
      <span className="tile-cv">
        <Cover url={book.coverUrl} color={book.coverColor} title={book.title} />
        {book.status === "read" && (
          <span className="flag ok" title="Finished">
            <Icon name="check" size={12} stroke={3} />
          </span>
        )}
        {book.status === "dnf" && <span className="flag">Set aside</span>}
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

export const fmtIndex = (i: number) => (Number.isInteger(i) ? String(i) : i.toFixed(1).replace(/\.0$/, ""));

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
