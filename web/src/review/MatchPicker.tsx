// Hardcover's candidates for a library book and a search for others, as rows
// to pick one from: the review screen and Change match on the book page.
// A link copied from hardcover.app finds that book.
import { useEffect, useState } from "react";
import { useHardcoverSearch, type HardcoverBook, type HardcoverCandidate } from "../api/review";
import { Icon } from "../library/icons";

type Row = { book: HardcoverBook; cand?: HardcoverCandidate };

export function MatchPicker({
  self,
  candidates,
  isPending,
  hide,
  picked,
  pick,
  link,
  onFound,
  autoFocus,
}: {
  /** The library book. */
  self: number;
  candidates?: HardcoverCandidate[];
  isPending: boolean;
  /** Books not to offer (the one linked now). */
  hide?: (h: HardcoverBook) => boolean;
  picked: number | null;
  pick: (id: number) => void;
  /** A double-click or Enter on the picked row. */
  link: (id: number) => void;
  /** The search results shown, for the caller to find the picked one. */
  onFound?: (books: HardcoverBook[]) => void;
  autoFocus?: boolean;
}) {
  const [q, setQ] = useState("");
  const [debounced, setDebounced] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => setDebounced(q), 300);
    return () => window.clearTimeout(t);
  }, [q]);
  const search = useHardcoverSearch(debounced);

  const cands: Row[] = (candidates ?? []).filter((c) => !hide?.(c.book)).map((c) => ({ book: c.book, cand: c }));
  const candIds = new Set((candidates ?? []).map((c) => c.book.id));
  const found: Row[] = (search.data ?? []).filter((h) => !candIds.has(h.id) && !hide?.(h)).map((h) => ({ book: h }));
  const foundKey = found.map((r) => r.book.id).join();
  useEffect(() => {
    onFound?.(found.map((r) => r.book));
  }, [foundKey]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <>
      {isPending ? (
        <div className="rv-rows">
          {[0, 1, 2].map((i) => (
            <div key={i} className="rv-row sk" />
          ))}
        </div>
      ) : cands.length > 0 ? (
        <div className="rv-rows" role="radiogroup" aria-label="Candidates">
          {cands.map((r) => (
            <HCRow key={r.book.id} row={r} self={self} on={picked === r.book.id} pick={pick} link={link} />
          ))}
        </div>
      ) : (
        <p className="rv-none">No candidates. Search for it below.</p>
      )}

      <label className="lib-search rv-search">
        <Icon name="search" size={17} />
        <input
          type="search"
          value={q}
          placeholder={cands.length ? "Not listed? Search Hardcover or paste a link" : "Search Hardcover by title, author, ISBN or link"}
          onChange={(e) => setQ(e.target.value)}
          autoFocus={autoFocus ?? cands.length === 0}
        />
        {q && (
          <button type="button" className="clear" onClick={() => setQ("")} aria-label="Clear">
            <Icon name="x" size={14} stroke={2.4} />
          </button>
        )}
      </label>
      {debounced.trim().length >= 2 &&
        (search.isError ? (
          <p className="rv-none">{(search.error as Error).message}</p>
        ) : search.isPending ? (
          <div className="rv-rows">
            <div className="rv-row sk" />
          </div>
        ) : found.length === 0 ? (
          <p className="rv-none">Nothing else found for “{debounced.trim()}”.</p>
        ) : (
          <div className={`rv-rows ${search.isPlaceholderData ? "stale" : ""}`} role="radiogroup" aria-label="Search results">
            {found.map((r) => (
              <HCRow key={r.book.id} row={r} self={self} on={picked === r.book.id} pick={pick} link={link} />
            ))}
          </div>
        ))}
    </>
  );
}

export function HCRow({
  row,
  self,
  on,
  pick,
  link,
  still,
}: {
  row: Row;
  self: number;
  on: boolean;
  pick: (id: number) => void;
  link: (id: number) => void;
  /** Shown only, not to pick (the book linked now). */
  still?: boolean;
}) {
  const { book: h, cand } = row;
  const replaces = cand?.reasons.includes("merged");
  const others = h.libraryBookIds.filter((id) => id !== self);
  const series = h.seriesName ? `${h.seriesName}${h.seriesPosition != null ? ` #${h.seriesPosition}` : ""}` : undefined;
  return (
    <div
      {...(still
        ? { className: "rv-row still" }
        : {
            role: "radio",
            "aria-checked": on,
            tabIndex: 0,
            className: `rv-row ${on ? "on" : ""}`,
            onClick: () => pick(h.id),
            onDoubleClick: () => link(h.id),
            onKeyDown: (e: React.KeyboardEvent) => {
              if (e.key === " " || e.key === "Enter") {
                e.preventDefault();
                if (e.key === "Enter" && on) link(h.id);
                else pick(h.id);
              }
            },
            title: "Click to pick, double-click to link",
          })}
    >
      <span className="rv-row-cv">
        {h.imageUrl ? <img src={h.imageUrl} alt="" loading="lazy" decoding="async" /> : <span>{h.title}</span>}
      </span>
      <span className="rv-row-main">
        <b>
          {h.title}
          {h.subtitle && <span className="sub">: {h.subtitle}</span>}
        </b>
        <small>
          {[h.authors.join(", ") || "Unknown author", h.releaseYear, h.pages ? `${h.pages} pages` : undefined]
            .filter(Boolean)
            .join(" · ")}
        </small>
        {series && <small className="ser">{series}</small>}
        <span className="chips">
          {replaces && <i className="good">Replaces the old entry</i>}
          {cand?.isbnSource === "printed" && <i className="good">ISBN printed in the book</i>}
          {cand?.isbnSource === "metadata" && <i>Same ISBN</i>}
          {!still && others.length > 0 && <i className="warn">Already linked to another book of yours</i>}
          {h.usersCount ? <i className="soft">{h.usersCount.toLocaleString()} readers</i> : null}
        </span>
      </span>
      <span className="rv-row-end">
        {cand && !replaces && <span className="score">{Math.round(cand.score * 100)} %</span>}
        {h.url && (
          <a href={h.url} target="_blank" rel="noreferrer" onClick={(e) => e.stopPropagation()} title="Open on hardcover.app">
            hardcover.app
          </a>
        )}
        {!still && <span className="tick">{on && <Icon name="check" size={15} stroke={3} />}</span>}
      </span>
    </div>
  );
}
