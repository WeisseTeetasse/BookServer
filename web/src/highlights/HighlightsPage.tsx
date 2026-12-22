// Every highlight and note from the Kobo, as quote cards: search, starred,
// by book, and the trash (30 days). Settings: Hardcover quotes.
import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { Icon } from "../library/icons";
import { failed, reason } from "../api/queryClient";
import { Empty, LoadFailed, Seg } from "../library/parts";
import {
  useHighlightSettings,
  useHighlightSummary,
  useHighlights,
  useSetHighlightSettings,
  type Highlight,
  type HighlightFilter,
} from "../api/highlights";
import { HighlightCard } from "./HighlightCard";
import "../library/library.css";
import "./highlights.css";

type View = "all" | "starred" | "trash";
type Sort = "newest" | "oldest" | "book";

export function HighlightsPage() {
  const [view, setView] = useState<View>("all");
  const [sort, setSort] = useState<Sort>("newest");
  const [q, setQ] = useState("");
  const [dq, setDq] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => setDq(q.trim()), 200);
    return () => window.clearTimeout(t);
  }, [q]);
  const filter: HighlightFilter = { q: dq || undefined, starred: view === "starred" || undefined, trash: view === "trash" || undefined, sort };
  const list = useHighlights(filter);
  const sum = useHighlightSummary().data;
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data]);
  const total = list.data?.pages[0]?.total ?? 0;

  // Load more when the end comes into view. Not after a failure: the end is
  // still in view then, so it would ask again without a pause for as long as
  // the server is down. The live stream's return, or Try again, goes on.
  const { hasNextPage, isFetching, isError, fetchNextPage } = list;
  const more = hasNextPage && !isFetching && !isError;
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = end.current;
    if (!el || !more) return;
    const io = new IntersectionObserver((e) => {
      if (e.some((x) => x.isIntersecting)) void fetchNextPage();
    }, { rootMargin: "800px" });
    io.observe(el);
    return () => io.disconnect();
  }, [more, items, fetchNextPage]); // `items`: a new observer after each page, in case the end is still in view

  return (
    <div className="lib hl-page">
      <header className="lib-head">
        <div className="lib-title">
          <h1>Highlights</h1>
          {sum && (
            <span className="lib-total">
              {sum.highlights.toLocaleString()} from {sum.books.toLocaleString()} {sum.books === 1 ? "book" : "books"}
            </span>
          )}
        </div>
        <span className="grow" />
        <label className="lib-search">
          <Icon name="search" size={16} stroke={2.2} />
          <input
            type="search"
            value={q}
            placeholder="Search quotes, notes, books, authors"
            aria-label="Search highlights"
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setQ("")}
          />
          {q && (
            <button type="button" className="clear" aria-label="Clear" onClick={() => setQ("")}>
              <Icon name="x" size={13} stroke={2.4} />
            </button>
          )}
        </label>
      </header>

      <div className="lib-bar">
        <Seg<View>
          label="Show"
          value={view}
          onChange={setView}
          options={[
            { value: "all", label: "All", count: sum?.highlights },
            { value: "starred", label: "Starred", count: sum?.starred },
            { value: "trash", label: "Trash", count: sum?.trash },
          ]}
        />
        {view !== "trash" && (
          <Seg<Sort>
            label="Order"
            value={sort}
            onChange={setSort}
            options={[
              { value: "newest", label: "Newest" },
              { value: "oldest", label: "Oldest" },
              { value: "book", label: "By book" },
            ]}
          />
        )}
        <span className="grow" />
        <HardcoverQuotes />
      </div>

      {view === "trash" && items.length > 0 && (
        <p className="muted small hl-trash-note">
          Deleted highlights stay here for 30 days. Deleting here never changes your Kobo.
        </p>
      )}

      {failed(list) && <LoadFailed what="The highlights" error={list.error} retry={list.refetch} />}
      {list.isSuccess && items.length === 0 && <EmptyState view={view} searching={!!dq} hasAny={(sum?.highlights ?? 0) > 0} />}

      {sort === "book" && view !== "trash" ? <ByBook items={items} /> : (
        <div className="hl-wall">
          {items.map((h) => (
            <HighlightCard key={h.id} h={h} />
          ))}
        </div>
      )}
      <div ref={end} />
      {list.isFetchingNextPage ? (
        <p className="muted small">Loading more…</p>
      ) : (
        isError && list.data && (
          <p className="muted small hl-end" role="alert">
            {list.isFetchNextPageError ? "Could not load more" : "This list may be out of date"}: {reason(list.error)}.{" "}
            <button type="button" className="lnk" onClick={() => void (list.isFetchNextPageError ? fetchNextPage() : list.refetch())}>
              Try again
            </button>
          </p>
        )
      )}
      {items.length > 0 && items.length >= total && total > 12 && <p className="muted small hl-end">That's all {total}.</p>}
    </div>
  );
}

function ByBook({ items }: { items: Highlight[] }) {
  const groups: { bookId: number; title: string; authors: string[]; items: Highlight[] }[] = [];
  for (const h of items) {
    const g = groups[groups.length - 1];
    if (g && g.bookId === h.bookId) g.items.push(h);
    else groups.push({ bookId: h.bookId, title: h.bookTitle, authors: h.authors, items: [h] });
  }
  return (
    <div className="hl-groups">
      {groups.map((g) => (
        <section key={g.bookId} className="hl-group">
          <h2>
            <Link to={`/books/${g.bookId}`}>{g.title}</Link>
            <small>
              {g.authors.join(", ")} · {g.items.length}
            </small>
          </h2>
          <div className="hl-wall">
            {g.items.map((h) => (
              <HighlightCard key={h.id} h={h} showBook={false} />
            ))}
          </div>
        </section>
      ))}
    </div>
  );
}

function EmptyState({ view, searching, hasAny }: { view: View; searching: boolean; hasAny: boolean }) {
  if (searching) return <Empty icon="search" title="No highlight matches" />;
  if (view === "starred") return <Empty icon="star" title="No starred highlights yet">Star the lines you love most.</Empty>;
  if (view === "trash") return <Empty icon="trash" title="The trash is empty" />;
  if (hasAny) return null;
  return (
    <Empty icon="highlighter" title="No highlights yet">
      Highlight a line on your Kobo and sync it: it shows up here with its book and page. Highlights you made
      earlier can be brought in once on the <Link to="/settings/kobo">Kobo settings</Link>.
    </Empty>
  );
}

/** The Hardcover quotes setting, as a small menu in the toolbar. */
function HardcoverQuotes() {
  const { data } = useHighlightSettings();
  const set = useSetHighlightSettings();
  if (!data) return null;
  return (
    <label className="sel hl-hc" id="setting-highlights.hardcoverQuotes" title="Send highlights of books linked to Hardcover to its reading journal">
      <span className="muted small">Quotes to Hardcover</span>
      <select
        value={data.hardcoverQuotes}
        onChange={(e) => set.mutate({ ...data, hardcoverQuotes: e.target.value as typeof data.hardcoverQuotes })}
      >
        <option value="off">Off</option>
        <option value="starred">Starred only</option>
        <option value="all">All highlights</option>
      </select>
      {/* Also for highlights sent one by one, so shown when the setting is off too. */}
      <select
        aria-label="Who sees them on Hardcover"
        title="Who sees your quotes on Hardcover"
        value={data.hardcoverPrivacy}
        onChange={(e) => set.mutate({ ...data, hardcoverPrivacy: e.target.value as typeof data.hardcoverPrivacy })}
      >
        <option value="private">Private</option>
        <option value="followers">Followers</option>
        <option value="public">Public</option>
      </select>
    </label>
  );
}
