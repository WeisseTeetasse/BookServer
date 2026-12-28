// /library, /library/authors, /library/series: the whole collection, as
// covers, as authors or as series. Filters live in the URL, so back and
// forward work and every view can be linked to.
//
// Books, Authors and Series stay in the page once visited, hidden while
// another tab shows (<Activity>): Safari spends about 1.5 ms on every cover
// image it shows again, so rebuilding a grid of 54 covers on each tab switch
// cost about 100 ms. A hidden tab's effects are cleaned up, so its grid stops
// following the window's scroll and loads nothing; it measures itself again
// when it shows. A tab whose filter changed while it was hidden is dropped
// instead of kept, and leaving the library drops them all.
import { Activity, useDeferredValue, useRef, useState, type ReactNode } from "react";
import { Link, NavLink, useLocation, useSearchParams } from "react-router";
import { useUploadBooks } from "../api/uploads";
import {
  isBookFile,
  useAuthors,
  useLibraryCounts,
  useSeriesList,
  type BookFilter,
  type BookSort,
  type GroupSort,
  type ReadingStatus,
} from "../api/library";
import { CoverGrid } from "./CoverGrid";
import { VirtualGrid, type VirtualGridProps } from "./VirtualGrid";
import { useAddressText } from "../components/useAddressText";
import { Icon } from "./icons";
import { useOnHide } from "./overlay";
import { CoverFan, Empty, STATUS, Seg } from "./parts";
import { FiltersButton, SaveSmartShelfButton, SelectButton, SelectionBar, ShelvesTab } from "./ShelvesPage";
import { useSelection } from "./selection";
import { useShuffleSeed } from "./shuffle";
import "./library.css";

const SORTS: { value: BookSort; label: string; order: "asc" | "desc" }[] = [
  { value: "added", label: "Recently added", order: "desc" },
  { value: "title", label: "Title", order: "asc" },
  { value: "author", label: "Author", order: "asc" },
  { value: "series", label: "Series", order: "asc" },
  { value: "published", label: "Year published", order: "desc" },
];

/** The library page's sorts; Random has no direction. */
const LIBRARY_SORTS: typeof SORTS = [...SORTS, { value: "random", label: "Random", order: "asc" }];

/**
 * Reads and writes the book filter in the URL's query string. `sorts` are the
 * page's own (the ones its Toolbar offers), for the direction each starts in.
 */
export function useBookFilterParams(defaults: { sort: BookSort } = { sort: "added" }, sorts: typeof SORTS = SORTS) {
  const [sp, setSp] = useSearchParams();
  const sort = (sp.get("sort") as BookSort | null) ?? defaults.sort;
  const startOrder = (by: BookSort) => sorts.find((s) => s.value === by)?.order ?? "asc";
  const order = (sp.get("order") as "asc" | "desc" | null) ?? startOrder(sort);
  const status = (sp.get("status") as ReadingStatus | null) ?? undefined;
  const q = sp.get("q") ?? "";
  // More filters (feat/shelves): rating, language, when added.
  const num = (k: string) => Number(sp.get(k)) || undefined;
  const minRating = num("rating");
  const language = sp.get("lang") || undefined;
  const addedWithinDays = num("added");
  const hardcoverListId = num("hclist");
  const update = (patch: Record<string, string | undefined>, state?: unknown) =>
    setSp(
      (prev) => {
        const next = new URLSearchParams(prev);
        for (const [k, v] of Object.entries(patch)) {
          if (v === undefined || v === "") next.delete(k);
          else next.set(k, v);
        }
        if (next.get("sort") === defaults.sort) next.delete("sort");
        const nextSort = (next.get("sort") as BookSort | null) ?? defaults.sort;
        if (next.get("order") === startOrder(nextSort)) next.delete("order");
        return next;
      },
      { replace: true, state },
    );
  return { q, sort, order, status, minRating, language, addedWithinDays, hardcoverListId, update };
}

const COVER_TABS = ["books", "authors", "series"] as const;
type CoverTab = (typeof COVER_TABS)[number];

/**
 * What a kept tab shows, as a string: when it differs from the one the tab
 * had when last shown, the hidden copy is out of date and is dropped.
 * Books depend on every filter in the address, authors and series only on
 * the search and their own sort.
 */
function tabKeys(q: string, search: string): Record<CoverTab, string> {
  const sp = new URLSearchParams(search);
  const gsort = sp.get("gsort") ?? "";
  sp.delete("q");
  sp.delete("gsort");
  sp.sort();
  const group = `${q}|${gsort}`;
  return { books: `${q}|${sp.toString()}`, authors: group, series: group };
}

export function LibraryPage({ tab }: { tab: "books" | "authors" | "series" | "shelves" }) {
  const f = useBookFilterParams();
  // Typing updates the URL a moment later, without adding history entries.
  const [text, setText] = useAddressText(f.q, (v, state) => f.update({ q: v || undefined }, state), 150);
  const q = useDeferredValue(text.trim());

  const counts = useLibraryCounts({ q: q || undefined, minRating: f.minRating, language: f.language, addedWithinDays: f.addedWithinDays, hardcoverListId: f.hardcoverListId });
  const loc = useLocation();
  const keep = loc.search; // tabs keep the search

  // The tabs kept in the page, each with the key it had when last shown.
  const keys = tabKeys(q, loc.search);
  const [kept, setKept] = useState<Partial<Record<CoverTab, string>>>({});
  // The tab on screen takes its current key; a hidden one whose key no longer
  // matches is forgotten (not just left out), so going back to the old filter
  // from another tab does not build it again in the background.
  const next: typeof kept = {};
  for (const t of COVER_TABS) if (t === tab || kept[t] === keys[t]) next[t] = keys[t];
  if (COVER_TABS.some((t) => next[t] !== kept[t])) setKept(next);
  const shown = (t: CoverTab) => t === tab || kept[t] === keys[t];
  const mode = (t: CoverTab) => (t === tab ? "visible" : "hidden");

  return (
    <div className="lib">
      <header className="lib-head">
        <div className="lib-title">
          <h1>{q ? <>Results for “{q}”</> : "Library"}</h1>
          {counts.data && <span className="lib-total">{counts.data.total.toLocaleString()} books</span>}
        </div>
        <nav className="lib-tabs" aria-label="Library views">
          <NavLink to={`/library${keep}`} end>
            <Icon name="grid" size={16} />
            Books
          </NavLink>
          <NavLink to={`/library/authors${keep}`}>
            <Icon name="user" size={16} />
            Authors
          </NavLink>
          <NavLink to={`/library/series${keep}`}>
            <Icon name="stack" size={16} />
            Series
          </NavLink>
          <NavLink to="/library/shelves">
            <Icon name="shelf" size={16} />
            Shelves
          </NavLink>
        </nav>
        <span className="grow" />
        {tab !== "shelves" && <label className="lib-search">
          <Icon name="search" size={17} />
          <input
            type="search"
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setText("")}
            placeholder={tab === "books" ? "Search titles, authors, series" : `Search ${tab}`}
            aria-label="Search the library"
          />
          {text && (
            <button type="button" className="clear" onClick={() => setText("")} aria-label="Clear search">
              <Icon name="x" size={14} stroke={2.4} />
            </button>
          )}
        </label>}
        <AddBooksButton />
      </header>

      {shown("books") && (
        <Activity mode={mode("books")}>
          <BooksTab q={q} />
        </Activity>
      )}
      {shown("authors") && (
        <Activity mode={mode("authors")}>
          <AuthorsTab q={q} />
        </Activity>
      )}
      {shown("series") && (
        <Activity mode={mode("series")}>
          <SeriesTab q={q} />
        </Activity>
      )}
      {tab === "shelves" && <ShelvesTab />}
    </div>
  );
}

function BooksTab({ q }: { q: string }) {
  const f = useBookFilterParams();
  const more = { minRating: f.minRating, language: f.language, addedWithinDays: f.addedWithinDays, hardcoverListId: f.hardcoverListId };
  const counts = useLibraryCounts({ q: q || undefined, ...more });
  const seed = useShuffleSeed();
  const random = f.sort === "random";
  const filter: BookFilter = {
    q: q || undefined,
    sort: f.sort,
    ...(random ? { seed } : { order: f.order }),
    status: f.status,
    ...more,
  };
  const sel = useSelection();
  useOnHide(sel.stop); // a hidden selection would come back with books no longer in view
  const filtered = !!(q || f.status || f.minRating || f.language || f.addedWithinDays || f.hardcoverListId);
  return (
    <>
      <Toolbar
        f={f}
        total={counts.data?.total}
        byStatus={counts.data?.status}
        sorts={LIBRARY_SORTS}
        extra={
          <>
            <FiltersButton f={f} />
            {filtered && (
              <SaveSmartShelfButton
                filter={{ q: q || undefined, status: f.status, ...more }}
                // Shelves have no random order: such a shelf gets its usual one.
                sort={random ? undefined : f.sort}
                order={random ? undefined : f.order}
              />
            )}
            <SelectButton sel={sel} />
          </>
        }
      />
      <CoverGrid
        filter={filter}
        select={sel}
        empty={
          filtered ? (
            <Empty icon="search" title="Nothing matches">
              Try a shorter search or another filter.{" "}
              <button
                className="lnk"
                onClick={() => f.update({ q: undefined, status: undefined, rating: undefined, lang: undefined, added: undefined, hclist: undefined })}
              >
                Show everything
              </button>
            </Empty>
          ) : (
            <Empty icon="upload" title="No books yet">
              Drop EPUB files anywhere on this page, or use Add books.
            </Empty>
          )
        }
      />
      <SelectionBar sel={sel} />
    </>
  );
}

/** Status filter, sort and order: shared by the library, author and series pages. */
export function Toolbar({
  f,
  total,
  byStatus,
  sorts = SORTS,
  extra,
}: {
  f: Pick<ReturnType<typeof useBookFilterParams>, "sort" | "order" | "status" | "update">;
  total?: number;
  byStatus?: Record<ReadingStatus, number>;
  sorts?: typeof SORTS;
  /** More buttons, left of the sort (e.g. filters, select). */
  extra?: ReactNode;
}) {
  const opts = [
    { value: "all", label: "All", count: total },
    ...STATUS.map((s) => ({ value: s.key as string, label: s.label, count: byStatus?.[s.key] })),
  ].filter((o) => o.value === "all" || o.value === f.status || !byStatus || (o.count ?? 0) > 0);
  return (
    <div className="lib-bar">
      <Seg
        label="Reading status"
        value={f.status ?? "all"}
        options={opts}
        onChange={(v) => f.update({ status: v === "all" ? undefined : v })}
      />
      <span className="grow" />
      {extra}
      <label className="sel">
        <span className="sr">Sort by</span>
        <select value={f.sort} onChange={(e) => f.update({ sort: e.target.value, order: undefined })}>
          {sorts.map((s) => (
            <option key={s.value} value={s.value}>
              {s.label}
            </option>
          ))}
        </select>
      </label>
      {f.sort !== "random" && <button
        type="button"
        className="ibtn"
        onClick={() => f.update({ order: f.order === "asc" ? "desc" : "asc" })}
        title={f.order === "asc" ? "Ascending; click for descending" : "Descending; click for ascending"}
        aria-label="Reverse order"
      >
        <Icon name="sort" size={17} className={f.order === "desc" ? "flip" : ""} />
      </button>}
    </div>
  );
}

const GROUP_SORTS: { value: GroupSort; label: string }[] = [
  { value: "name", label: "Name" },
  { value: "books", label: "Most books" },
  { value: "added", label: "Recently added" },
];

function useGroupSort() {
  const [sp, setSp] = useSearchParams();
  const sort = (sp.get("gsort") as GroupSort | null) ?? "name";
  const set = (v: GroupSort) =>
    setSp(
      (p) => {
        const n = new URLSearchParams(p);
        if (v === "name") n.delete("gsort");
        else n.set("gsort", v);
        return n;
      },
      { replace: true },
    );
  return [sort, set] as const;
}

function AuthorsTab({ q }: { q: string }) {
  const [sort, setSort] = useGroupSort();
  const { data, isPending, isError, error, isPlaceholderData } = useAuthors({ q: q || undefined, sort });
  const items = data?.items ?? [];
  return (
    <>
      <div className="lib-bar">
        <span className="muted">{data ? `${items.length.toLocaleString()} authors` : ""}</span>
        <span className="grow" />
        <Seg label="Sort authors" value={sort} options={GROUP_SORTS} onChange={setSort} />
      </div>
      {isError && <p className="error">{String(error)}</p>}
      {!isPending && data?.items.length === 0 ? (
        <Empty icon="user" title={q ? "No author matches" : "No authors yet"} />
      ) : (
        <GroupGrid
          kind="authors"
          count={items.length}
          stale={isPlaceholderData}
          resetKey={`${q}|${sort}`}
          itemKey={(i) => items[i].id}
          renderItem={(i) => {
            const a = items[i];
            return (
              <Link to={`/authors/${a.id}`} className="group">
                <CoverFan covers={a.covers} />
                <b>{a.name}</b>
                <small>
                  {a.bookCount} {a.bookCount === 1 ? "book" : "books"}
                  {a.readCount > 0 && ` · ${a.readCount} read`}
                </small>
              </Link>
            );
          }}
        />
      )}
    </>
  );
}

function SeriesTab({ q }: { q: string }) {
  const [sort, setSort] = useGroupSort();
  const { data, isPending, isError, error, isPlaceholderData } = useSeriesList({ q: q || undefined, sort });
  const items = data?.items ?? [];
  return (
    <>
      <div className="lib-bar">
        <span className="muted">{data ? `${items.length.toLocaleString()} series` : ""}</span>
        <span className="grow" />
        <Seg label="Sort series" value={sort} options={GROUP_SORTS} onChange={setSort} />
      </div>
      {isError && <p className="error">{String(error)}</p>}
      {!isPending && data?.items.length === 0 ? (
        <Empty icon="stack" title={q ? "No series matches" : "No series yet"} />
      ) : (
        <GroupGrid
          kind="series"
          count={items.length}
          stale={isPlaceholderData}
          resetKey={`${q}|${sort}`}
          itemKey={(i) => items[i].id}
          renderItem={(i) => {
            const s = items[i];
            return (
              <Link to={`/series/${s.id}`} className="group">
                <CoverFan covers={s.covers} />
                <b>{s.name}</b>
                <small>
                  {s.authors.slice(0, 2).map((a) => a.name).join(", ")}
                  {s.authors.length > 2 && " and others"}
                </small>
                <SeriesMeter read={s.readCount} total={s.bookCount} />
              </Link>
            );
          }}
        />
      )}
    </>
  );
}

/** Author and series cards: at least 200 px wide (two across on a phone), only the rows on screen rendered. */
function GroupGrid({
  stale,
  ...rest
}: { stale: boolean } & Pick<VirtualGridProps, "kind" | "count" | "resetKey" | "itemKey" | "renderItem">) {
  return (
    <VirtualGrid
      {...rest}
      minTile={(width) => (width < 560 ? 140 : 200)}
      gapX={26}
      gapY={34}
      // The fan of covers is 4:3, then the name and one or two lines under it.
      estimate={(w) => w * 0.75 + (rest.kind === "series" ? 80 : 56)}
      className={`groups ${stale ? "stale" : ""}`}
    />
  );
}

export function SeriesMeter({ read, total }: { read: number; total: number }) {
  return (
    <span className="smeter" title={`${read} of ${total} read`}>
      <span className="smeter-bar">
        <i style={{ transform: `scaleX(${total ? read / total : 0})` }} />
      </span>
      <span>
        {read}/{total}
      </span>
    </span>
  );
}

/** Opens the file picker; the files go to the server in the background. */
export function AddBooksButton() {
  const upload = useUploadBooks();
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <button type="button" className="btn-dark" onClick={() => input.current?.click()}>
        <Icon name="plus" size={16} stroke={2.4} />
        Add books
      </button>
      <input
        ref={input}
        type="file"
        accept=".epub,.kepub,application/epub+zip"
        multiple
        hidden
        onChange={(e) => {
          const files = Array.from(e.target.files ?? []).filter(isBookFile);
          if (files.length) upload.mutate({ files });
          e.target.value = "";
        }}
      />
    </>
  );
}
