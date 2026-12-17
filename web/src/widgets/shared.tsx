// Building blocks that widgets share: a header, covers, an empty state.
import type { ReactNode } from "react";
import { Link } from "react-router";
import { absoluteUrl, type BookSummary } from "../api/client";
import { Icon, type IconName } from "../components/Icon";

/** Where a book opens. The Library UI owns the book page; change this one line if its path differs. */
export const bookHref = (id: number) => `/books/${id}`;

export function coverSrc(b: Pick<BookSummary, "coverUrl">, size: "thumb" | "full" = "thumb") {
  if (!b.coverUrl) return undefined;
  const url = absoluteUrl(b.coverUrl);
  return size === "full" ? url + (url.includes("?") ? "&" : "?") + "size=full" : url;
}

export function WidgetHeader({ icon, title, children }: { icon: IconName; title: string; children?: ReactNode }) {
  return (
    <header className="wh">
      <h3>
        <Icon name={icon} size={17} className="wh-ic" />
        <span>{title}</span>
      </h3>
      {children}
    </header>
  );
}

export function MoreLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link className="wh-more" to={to}>
      {children}
      <Icon name="right" size={13} stroke={2.4} />
    </Link>
  );
}

export function BookCover({ book, size = "thumb" }: { book: BookSummary; size?: "thumb" | "full" }) {
  const src = coverSrc(book, size);
  return (
    <span className="bc" style={{ background: book.coverColor ?? undefined }}>
      {src ? <img src={src} alt="" loading="lazy" decoding="async" draggable={false} /> : <span className="bc-none">{book.title}</span>}
      {book.status === "reading" && book.progress != null && (
        <i className="bc-prog" style={{ width: `${Math.round(book.progress * 100)}%` }} />
      )}
    </span>
  );
}

/** A row of covers that fills the widget's height; as many as fit whole, at most `max` (0 = no limit). */
export function CoverStrip({ books, max = 0 }: { books: BookSummary[]; max?: number }) {
  return (
    <div className="strip">
      {(max > 0 ? books.slice(0, max) : books).map((b) => (
        <Link key={b.id} to={bookHref(b.id)} className="strip-item" title={`${b.title} · ${b.authors.map((a) => a.name).join(", ")}`}>
          <BookCover book={b} />
          <span className="strip-cap">
            <b>{b.title}</b>
            <small>{b.authors.map((a) => a.name).join(", ")}</small>
          </span>
        </Link>
      ))}
    </div>
  );
}

export function WidgetEmpty({ title, children, icon }: { title: string; children?: ReactNode; icon?: IconName }) {
  return (
    <div className="w-empty">
      {icon && <Icon name={icon} size={22} />}
      <b>{title}</b>
      {children && <small>{children}</small>}
    </div>
  );
}

/** A query that failed with nothing cached to show (cached data stays on screen through a failed refetch). */
export const failed = (q: { isError: boolean; data?: unknown }) => q.isError && q.data === undefined;

/** The server answered with an error and nothing is cached: say so, never pretend it is empty, and offer a retry. */
export function WidgetError({ onRetry, children }: { onRetry: () => unknown; children?: ReactNode }) {
  return (
    <div className="w-empty w-error" role="alert">
      <b>Couldn’t load this</b>
      <small>{children ?? "The server answered with an error."}</small>
      <button type="button" className="w-retry" onClick={() => void onRetry()}>
        Try again
      </button>
    </div>
  );
}

/** Placeholder rows while the first fetch runs (normally only on a cold start). */
export function WidgetLoading() {
  return <div className="w-loading" aria-busy="true" />;
}
