// The search field in the floating top bar (every page, home too; tucked away
// until ⌘K on library pages with a search field of their own). Finds
// books, authors, series, shelves, reading statuses and settings (from the
// server) plus this UI's pages, commands and widgets, in one list ranked
// best first. ⌘K or / focuses it; arrows and Enter pick; Esc closes.
//
// Searching inside the books is separate, so common words don't flood the
// list: the last line offers it, `in:` or "quotes" run it at once, and it
// runs by itself when nothing is found by name.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { Link, useLocation, useNavigate } from "react-router";
import { absoluteUrl } from "../api/client";
import { useRefreshHardcover, useRunSync } from "../api/hcsync";
import { usePref } from "../api/hooks";
import { useSearch, useTextSearch, type SearchHit, type SearchKind, type TextSearchBook } from "../api/search";
import { reason } from "../api/queryClient";
import { useUploadBooks } from "../api/uploads";
import { isBookFile } from "../api/library";
import { STATUS_LABEL as STATUS_NAMES } from "../api/status";
import { Icon, type IconName } from "../components/Icon";
import { defaultItems, LAYOUT_KEY, type HomeLayout } from "../home/layout";
import { widgetList } from "../widgets/registry";
import { ACTIONS, PAGES, scoreEntry, settingHref, textQuery } from "./local";
import { passageHref } from "./passage";
import { PassageLink } from "./PassageLink";
import { Snippet } from "./Snippet";
import "./search.css";

type Row = { key: string; go: () => void; node: (active: boolean) => ReactNode };
type Section = { key: string; title: string; best: number; order: number; rows: Row[]; footer?: ReactNode };

const KIND_TITLE: Record<SearchKind, string> = {
  book: "Books",
  author: "Authors",
  series: "Series",
  shelf: "Shelves",
  status: "Reading status",
  setting: "Settings",
};
const STATUS_LABEL: Record<string, string> = STATUS_NAMES;
const KIND_ORDER: SearchKind[] = ["book", "author", "series", "shelf", "status", "setting"];

/** Most hits of one kind the server sends per request (openapi: /search limit). */
const MORE_MAX = 100;
const MORE_STEP = 50;
/** Authors, series and shelves: the server looks at this many names at most, so a total of 500 means "500 or more". */
const NAME_CAP = 500;

const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

function useDebounced<T>(v: T, ms: number): T {
  const [d, setD] = useState(v);
  useEffect(() => {
    const t = window.setTimeout(() => setD(v), ms);
    return () => window.clearTimeout(t);
  }, [v, ms]);
  return d;
}

/**
 * `tucked`: the page has a search field of its own, so this one stays out of
 * the top bar until ⌘K (or /) opens it.
 */
export function SearchBox({ tucked = false }: { tucked?: boolean }) {
  const nav = useNavigate();
  const loc = useLocation();
  const [q, setQ] = useState("");
  const [open, setOpen] = useState(false);
  // The highlighted row, by its identity: rows that arrive later never inherit another row's place.
  const [activeKey, setActiveKey] = useState<string | null>(null);
  // Enter pressed before the rows for the typed text arrived: runs once they have (BS-56).
  // It belongs to one text in one opening of the panel; every way of closing it starts a new session.
  const [pendingEnter, setPendingEnter] = useState<{ q: string; session: number } | null>(null);
  const session = useRef(0);
  const [textOn, setTextOn] = useState(false); // asked for the search inside books
  const [more, setMore] = useState<{ kind: SearchKind; limit: number } | null>(null);
  const wrap = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const file = useRef<HTMLInputElement>(null);
  const mouse = useRef<{ x: number; y: number } | null>(null); // where it last was over the rows
  const upload = useUploadBooks();
  // The panel closes when a command runs, so a failure is shown by the app-wide message.
  const runSync = useRunSync(false);
  const refreshHardcover = useRefreshHardcover(false);
  const { data: layout } = usePref<HomeLayout>(LAYOUT_KEY);

  const dq = useDebounced(q, 80);
  const tq = textQuery(dq); // `in:` / "quotes": straight inside the books
  const nameQ = tq === null ? dq.trim() : "";
  const res = useSearch(nameQ);
  const moreRes = useSearch(more ? nameQ : "", { kind: more?.kind, limit: more?.limit });
  // Only "more" rows of this query and kind (a disabled query keeps the last data it had).
  const moreGroup =
    more && moreRes.data?.query === nameQ && moreRes.data.groups[0]?.kind === more.kind ? moreRes.data.groups[0] : undefined;

  // A new query starts fresh.
  useEffect(() => {
    setActiveKey(null);
    setTextOn(false);
    setMore(null);
  }, [nameQ, tq]);

  // Closes the panel, and an Enter still waiting for its rows with it: a late
  // answer must not run anything. The ref counts at once, also for effects of the same render.
  const dismiss = () => {
    session.current++;
    setPendingEnter(null);
    setOpen(false);
  };

  // Close on navigation.
  useEffect(() => {
    dismiss();
  }, [loc.pathname, loc.search]);

  // ⌘K / Ctrl-K anywhere, "/" outside fields.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // A modal dialog owns the keyboard; the field behind it must not take the focus (BS-61).
      if (document.querySelector('[aria-modal="true"]')) return;
      const t = e.target as HTMLElement;
      const typing = t.closest("input, textarea, select, [contenteditable=true]");
      if (((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") || (e.key === "/" && !typing)) {
        e.preventDefault();
        flushSync(() => setOpen(true)); // a tucked field must be on screen before it can take the focus
        input.current?.focus();
        input.current?.select();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // Click outside closes.
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!wrap.current?.contains(e.target as Node)) dismiss();
    };
    window.addEventListener("pointerdown", onDown);
    return () => window.removeEventListener("pointerdown", onDown);
  }, [open]);

  const done = (to?: string, state?: unknown) => {
    dismiss();
    setQ("");
    input.current?.blur();
    // Already there: like a link to the page you are on, no second history entry.
    if (to) nav(to, { state, replace: to === loc.pathname + loc.search + loc.hash });
  };

  const runAction = (id: string) => {
    switch (id) {
      case "upload":
        file.current?.click();
        return done();
      case "arrange":
        return done("/", { arrange: true });
      case "hcsync":
        runSync.start();
        return done();
      case "hcfetch":
        refreshHardcover.mutate();
        return done();
      case "newshelf":
        return done("/library/shelves", { newShelf: "manual" });
    }
  };

  // ---- sections ----
  // Never saved yet: the board shows its defaults.
  const onHome = useMemo(() => new Set((layout?.items ?? defaultItems()).map((i) => i.type)), [layout]);
  const sections: Section[] = useMemo(() => {
    const out: Section[] = [];
    if (!nameQ) return out;
    const groups = res.data?.groups ?? [];
    for (const g of groups) {
      const shown = more?.kind === g.kind && moreGroup && moreGroup.items.length >= g.items.length ? moreGroup : g;
      const rows = shown.items.map((h, i) => hitRow(h, hitKey(h, g.kind, i), done));
      let footer: ReactNode;
      if (g.total > shown.items.length) {
        const n = shown.items.length;
        footer =
          g.kind === "book" ? (
            // The library's search finds every book this one does (same fields, BS-57).
            <button type="button" className="sr-more" onClick={() => done(`/library?q=${encodeURIComponent(nameQ)}`)}>
              All {g.total} books in the library <Icon name="right" size={13} stroke={2.4} />
            </button>
          ) : n >= MORE_MAX ? (
            <p className="sr-cap">
              The first {n} of {g.total >= NAME_CAP ? `${NAME_CAP}+` : g.total}. Type more to narrow it down.
            </p>
          ) : (
            <button
              type="button"
              className="sr-more"
              disabled={more?.kind === g.kind && moreRes.isFetching}
              onClick={() => setMore({ kind: g.kind, limit: Math.min(n + MORE_STEP, MORE_MAX) })}
            >
              {g.total >= NAME_CAP ? "More" : `${g.total - n} more`}
            </button>
          );
      }
      out.push({
        key: g.kind,
        title: KIND_TITLE[g.kind],
        best: g.items[0]?.score ?? 0,
        order: KIND_ORDER.indexOf(g.kind),
        rows,
        footer,
      });
    }

    // This UI's own: pages and commands, widgets.
    const go: { s: number; row: Row }[] = [];
    for (const p of PAGES) {
      const s = scoreEntry(nameQ, p.label, p.keywords);
      if (s > 0)
        go.push({
          s,
          row: simpleRow(`page-${p.id}`, p.icon, p.label, p.hint, "Page", () => done(p.to)),
        });
    }
    for (const a of ACTIONS) {
      const s = scoreEntry(nameQ, a.label, a.keywords);
      if (s > 0) go.push({ s, row: simpleRow(`act-${a.id}`, a.icon, a.label, a.hint, "Command", () => runAction(a.id)) });
    }
    go.sort((a, b) => b.s - a.s);
    if (go.length)
      out.push({ key: "go", title: "Pages and commands", best: go[0].s, order: 10, rows: go.slice(0, 6).map((x) => x.row) });

    const ws: { s: number; row: Row }[] = [];
    for (const w of widgetList) {
      const s = scoreEntry(nameQ, w.name, [w.desc, "widget"]);
      if (s <= 0) continue;
      const there = onHome.has(w.type);
      ws.push({
        s,
        row: simpleRow(
          `w-${w.type}`,
          w.icon,
          w.name,
          w.desc,
          there ? "Show on home" : "Add to home",
          () => done("/", { widget: w.type, add: !there }),
        ),
      });
    }
    ws.sort((a, b) => b.s - a.s);
    if (ws.length) out.push({ key: "widgets", title: "Widgets", best: ws[0].s, order: 11, rows: ws.slice(0, 5).map((x) => x.row) });

    out.sort((a, b) => b.best - a.best || a.order - b.order);
    return out;
  }, [res.data, moreGroup, moreRes.isFetching, more, nameQ, onHome]);

  // The reader in a window of its own. Safari refuses one when the Enter was
  // pressed before its row arrived: then the reader takes this window.
  const openReader = (href: string) => {
    const w = window.open(href, "_blank");
    if (w) w.opener = null;
    else void nav(href);
  };

  // ---- inside the books ----
  const nameDone = nameQ !== "" && res.isSuccess && !res.isPlaceholderData && !res.isFetching;
  const nothing = nameDone && sections.length === 0;
  const textQ = tq ?? dq.trim();
  const textWanted = tq !== null || textOn || nothing;
  const text = useTextSearch(textWanted ? textQ : "");

  // The passage link uses the text these results were found for, which may still be the previous one.
  const foundFor = text.data?.query ?? textQ;
  const textRows: Row[] = (text.data?.items ?? []).map((it) => {
    const bookPage = () => done(`/books/${it.book.id}?find=${encodeURIComponent(foundFor)}`);
    // Enter, or a click beside the links: the reader at the first passage.
    const first = it.snippets.map((s) => passageHref(it.book.id, foundFor, s)).find((href) => href !== null);
    return textRow(it, foundFor, first ? () => openReader(first) : bookPage, bookPage);
  });
  const shownText = textRows.length;
  const moreText = () => {
    input.current?.focus(); // a click took the focus; the arrows go on from here
    setActiveKey(moreKey(foundFor, shownText)); // also when clicked: see firstNew
    if (!text.isFetchingNextPage) void text.fetchNextPage();
  };
  // A row like the others, so the arrows and Enter reach it.
  const moreTextRow: Row | null = text.hasNextPage
    ? {
        key: moreKey(foundFor, shownText),
        go: moreText,
        node: (a) => (
          <div className={`sr-row sr-morerow ${a ? "on" : ""}`}>
            {text.isFetchingNextPage
              ? "Loading more books…"
              : text.isFetchNextPageError
                ? `Could not load more: ${reason(text.error)}. Try again`
                : "Show more books"}
          </div>
        ),
      }
    : null;
  const insideRows = moreTextRow ? [...textRows, moreTextRow] : textRows;
  const offerRow: Row | null =
    dq.trim() && !textWanted
      ? {
          key: "offer",
          go: () => setTextOn(true),
          node: (a) => (
            <div className={`sr-row sr-offer ${a ? "on" : ""}`}>
              <span className="sr-ic"><Icon name="search" size={16} stroke={2.2} /></span>
              <span className="sr-main">
                <span className="sr-title">Search inside all books for “{dq.trim()}”</span>
                <span className="sr-sub">Every word of every book. Tip: type in: or use "quotes" to go there at once.</span>
              </span>
              <kbd className="sr-kbd">↵</kbd>
            </div>
          ),
        }
      : null;

  // Order of rows for the keyboard: text results first when they were asked for explicitly.
  const explicitText = tq !== null || textOn;
  const nameRows = sections.flatMap((s) => s.rows);
  const allRows: Row[] = explicitText
    ? [...insideRows, ...nameRows]
    : nothing
      ? insideRows
      : [...nameRows, ...(offerRow ? [offerRow] : [])];
  const idx = new Map(allRows.map((r, i) => [r.key, i]));
  // "Show more" was chosen and its books are here: go on at the first new one.
  const firstNew = textRows.findIndex((_, n) => n > 0 && activeKey === moreKey(foundFor, n));
  const active = (activeKey !== null ? idx.get(firstNew > 0 ? textRows[firstNew].key : activeKey) : undefined) ?? 0;
  const isOn = (r: Row) => idx.get(r.key) === active;

  // The rows on screen belong to exactly the text in the field: no debounce
  // waiting, no earlier query's results kept on screen while the new ones load.
  const settled =
    q === dq &&
    (nameQ === "" || (res.isSuccess && !res.isPlaceholderData && res.data.query === nameQ)) &&
    (!textWanted || textQ === "" || (text.data !== undefined && !text.isPlaceholderData && text.data.query === textQ));

  useEffect(() => {
    list.current?.querySelector(".sr-row.on")?.scrollIntoView({ block: "nearest" });
  }, [active, activeKey]);

  // Enter that came early: run the chosen row once the rows are this text's own; drop it when the text changes.
  const runRef = useRef<() => void>(() => {});
  runRef.current = () => allRows[active]?.go();
  useEffect(() => {
    if (pendingEnter === null) return;
    if (!open || pendingEnter.q !== q || pendingEnter.session !== session.current) setPendingEnter(null);
    else if (settled) {
      setPendingEnter(null);
      runRef.current();
    }
  }, [pendingEnter, q, settled, open]);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setOpen(true);
      setActiveKey(allRows[Math.min(active + 1, allRows.length - 1)]?.key ?? null);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveKey(allRows[Math.max(active - 1, 0)]?.key ?? null);
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (e.nativeEvent.isComposing) return;
      if (!open) setOpen(true); // show the rows first; never run one that is not on screen
      else if (settled) allRows[active]?.go();
      else {
        setActiveKey(null); // the rows on screen are for other text: take the best of the new ones
        setPendingEnter({ q, session: session.current });
      }
    } else if (e.key === "Escape") {
      e.preventDefault();
      setPendingEnter(null);
      if (q) setQ("");
      else {
        dismiss();
        input.current?.blur();
      }
    }
  };

  // The arrows scroll the list under a resting mouse, and the browser reports
  // that as a mouse move: only a mouse that really moved picks a row.
  const onMouseMove = (e: React.MouseEvent, key: string) => {
    const was = mouse.current;
    mouse.current = { x: e.clientX, y: e.clientY };
    if (was && (was.x !== e.clientX || was.y !== e.clientY)) setActiveKey(key);
  };

  const renderRow = (r: Row) => (
    <div key={r.key} role="option" aria-selected={isOn(r)} onMouseMove={(e) => onMouseMove(e, r.key)} onClick={r.go}>
      {r.node(isOn(r))}
    </div>
  );

  const textBlock = textWanted && (
    <div className="sr-sec sr-text">
      <div className="sr-head">
        <span>{nothing ? `Nothing by that name. Inside the books` : "Inside the books"}</span>
        {text.data && (
          <span className="sr-count">
            {text.data.total === 0 ? "no matches" : `${shownText < text.data.total ? `${shownText} of ` : ""}${text.data.total} ${text.data.total === 1 ? "book" : "books"}`}
            {text.data.index.indexed < text.data.index.books &&
              ` · still reading ${text.data.index.books - text.data.index.indexed} books`}
          </span>
        )}
        {text.isFetching && <span className="sr-spin" />}
      </div>
      {insideRows.map(renderRow)}
      {text.data && text.data.total === 0 && <p className="sr-none">No book has “{textQ}” in it.</p>}
    </div>
  );

  const show = open;

  // The panel is wider than the field; keep it inside the window on the right
  // (the top bar's own padding is the margin), shifting it left as needed.
  useLayoutEffect(() => {
    const panel = list.current;
    const box = wrap.current;
    if (!show || !panel || !box) return;
    const place = () => {
      panel.style.left = "";
      if (getComputedStyle(panel).position === "fixed") return; // narrow windows: full width already
      const bar = box.closest(".topbar");
      const margin = bar ? parseFloat(getComputedStyle(bar).paddingRight) || 16 : 16;
      const over = box.getBoundingClientRect().left + panel.offsetWidth - (document.documentElement.clientWidth - margin);
      if (over > 0) panel.style.left = `${-over}px`;
    };
    place();
    window.addEventListener("resize", place);
    // The field also moves when something beside it changes width while the
    // panel is open (the connection badge, the page's own buttons).
    const beside = new ResizeObserver(place);
    for (const el of box.closest(".topbar")?.children ?? []) beside.observe(el);
    return () => {
      window.removeEventListener("resize", place);
      beside.disconnect();
    };
  }, [show]);

  return (
    <div className={`sbox ${show ? "is-open" : ""}`} ref={wrap} hidden={tucked && !show}>
      <label className="sbox-field glass" title={`Search (${isMac ? "⌘K" : "Ctrl K"})`}>
        <Icon name="search" size={17} stroke={2.1} />
        <input
          ref={input}
          type="search"
          value={q}
          placeholder="Search"
          aria-label="Search everything"
          autoComplete="off"
          autoCorrect="off"
          spellCheck={false}
          enterKeyHint="search"
          onChange={(e) => {
            setQ(e.target.value);
            setOpen(true);
          }}
          onFocus={() => setOpen(true)}
          onKeyDown={onKeyDown}
          role="combobox"
          aria-expanded={show}
          aria-controls="sbox-list"
        />
        {q && (
          <button type="button" className="sbox-clear" aria-label="Clear" onClick={() => { setPendingEnter(null); setQ(""); input.current?.focus(); }}>
            <Icon name="x" size={14} stroke={2.4} />
          </button>
        )}
      </label>
      <input
        ref={file}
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
      {show && (
        <div className="sbox-panel" id="sbox-list" role="listbox" ref={list}>
          {!dq.trim() ? (
            <Start go={(to) => done(to)} />
          ) : (
            <>
              {explicitText && textBlock}
              {!(tq !== null) &&
                sections.map((s) => (
                  <div className="sr-sec" key={s.key}>
                    <div className="sr-head">
                      <span>{s.title}</span>
                    </div>
                    {s.rows.map(renderRow)}
                    {s.footer}
                  </div>
                ))}
              {!explicitText && nothing && textBlock}
              {!explicitText && !nothing && nameQ && res.isPending && <p className="sr-none">Searching…</p>}
              {offerRow && renderRow(offerRow)}
            </>
          )}
        </div>
      )}
    </div>
  );
}

function Start({ go }: { go: (to: string) => void }) {
  return (
    <div className="sr-start">
      <p className="sr-hint">
        Books, authors, series, shelves, settings, pages and widgets. Type <b>in:</b> or use <b>"quotes"</b> to search inside every book.
      </p>
      <div className="sr-chips">
        {PAGES.map((p) => (
          <button key={p.id} type="button" className="sr-chip" onClick={() => go(p.to)}>
            <Icon name={p.icon} size={14} stroke={2.1} />
            {p.label}
          </button>
        ))}
      </div>
    </div>
  );
}

function simpleRow(key: string, icon: IconName, title: string, sub: string, tag: string, go: () => void): Row {
  return {
    key,
    go,
    node: (a) => (
      <div className={`sr-row ${a ? "on" : ""}`}>
        <span className="sr-ic"><Icon name={icon} size={16} stroke={2} /></span>
        <span className="sr-main">
          <span className="sr-title">{title}</span>
          <span className="sr-sub">{sub}</span>
        </span>
        <span className="sr-tag">{tag}</span>
      </div>
    ),
  };
}

function Thumb({ url, color }: { url?: string; color?: string }) {
  return (
    <span className="sr-cv" style={{ background: color ?? "#d9d0bf" }}>
      {url && <img src={absoluteUrl(url)} alt="" loading="lazy" decoding="async" />}
    </span>
  );
}

/** "Show more" after the first n books found for this text. */
const moreKey = (q: string, n: number) => `text-more-${n}-${q}`;

/** A row's identity: the same hit keeps its key when the results around it change. */
function hitKey(h: SearchHit, kind: SearchKind, i: number): string {
  const id = h.book?.id ?? h.author?.id ?? h.series?.id ?? h.shelf?.id ?? h.status?.status ?? h.setting?.key;
  return id !== undefined ? `${kind}-${id}` : `${kind}-#${i}`;
}

function hitRow(h: SearchHit, key: string, done: (to?: string) => void): Row {
  if (h.book) {
    const b = h.book;
    const authors = b.authors.map((a) => a.name).join(", ");
    let sub = authors;
    if (h.matched === "isbn" && h.isbn) sub = `ISBN ${h.isbn} · ${authors}`;
    else if (h.matched === "tag" && h.tags?.length) sub = `${h.tags.join(", ")} · ${authors}`;
    else if (b.series && h.matched === "series") sub = `${b.series.name}${b.series.index != null ? ` #${b.series.index}` : ""} · ${authors}`;
    return {
      key,
      go: () => done(`/books/${b.id}`),
      node: (a) => (
        <div className={`sr-row ${a ? "on" : ""}`}>
          <Thumb url={b.coverUrl} color={b.coverColor} />
          <span className="sr-main">
            <span className="sr-title">{b.title}</span>
            <span className="sr-sub">{sub}</span>
          </span>
          <span className="sr-tag">{STATUS_LABEL[b.status] ?? ""}</span>
        </div>
      ),
    };
  }
  if (h.author) {
    const x = h.author;
    return {
      key,
      go: () => done(`/authors/${x.id}`),
      node: (a) => (
        <div className={`sr-row ${a ? "on" : ""}`}>
          <Thumb url={x.covers[0]?.url} color={x.covers[0]?.color} />
          <span className="sr-main">
            <span className="sr-title">{x.name}</span>
            <span className="sr-sub">{x.bookCount} {x.bookCount === 1 ? "book" : "books"}{x.readCount ? ` · ${x.readCount} read` : ""}</span>
          </span>
          <span className="sr-tag">Author</span>
        </div>
      ),
    };
  }
  if (h.series) {
    const x = h.series;
    return {
      key,
      go: () => done(`/series/${x.id}`),
      node: (a) => (
        <div className={`sr-row ${a ? "on" : ""}`}>
          <Thumb url={x.covers[0]?.url} color={x.covers[0]?.color} />
          <span className="sr-main">
            <span className="sr-title">{x.name}</span>
            <span className="sr-sub">{x.authors.map((y) => y.name).join(", ")} · {x.bookCount} {x.bookCount === 1 ? "book" : "books"}</span>
          </span>
          <span className="sr-tag">Series</span>
        </div>
      ),
    };
  }
  if (h.shelf) {
    const x = h.shelf;
    return {
      key,
      go: () => done(`/shelves/${x.id}`),
      node: (a) => (
        <div className={`sr-row ${a ? "on" : ""}`}>
          <Thumb url={x.covers[0]?.url} color={x.covers[0]?.color} />
          <span className="sr-main">
            <span className="sr-title">{x.name}</span>
            <span className="sr-sub">{x.kind === "smart" ? "Smart shelf" : "Shelf"} · {x.bookCount} {x.bookCount === 1 ? "book" : "books"}</span>
          </span>
          <span className="sr-tag">Shelf</span>
        </div>
      ),
    };
  }
  if (h.status) {
    const x = h.status;
    return {
      key,
      go: () => done(`/library?status=${x.status}`),
      node: (a) => (
        <div className={`sr-row ${a ? "on" : ""}`}>
          <Thumb url={x.covers[0]?.url} color={x.covers[0]?.color} />
          <span className="sr-main">
            <span className="sr-title">{STATUS_LABEL[x.status]}</span>
            <span className="sr-sub">{x.bookCount} {x.bookCount === 1 ? "book" : "books"}</span>
          </span>
          <span className="sr-tag">Status</span>
        </div>
      ),
    };
  }
  const s = h.setting!;
  return simpleRow(key, "gear", s.label, `${s.sectionLabel} · ${s.description}`, "Setting", () => done(settingHref(s)));
}

/** A book found by its text: its passages open the reader there, its cover and title the book page. */
function textRow(it: TextSearchBook, q: string, go: () => void, bookPage: () => void): Row {
  const b = it.book;
  const to = `/books/${b.id}?find=${encodeURIComponent(q)}`;
  const toBook = (e: MouseEvent) => {
    e.stopPropagation();
    if (e.metaKey || e.ctrlKey || e.shiftKey) return; // the browser opens it elsewhere
    e.preventDefault();
    bookPage();
  };
  return {
    key: `text-${b.id}`,
    go,
    node: (a) => (
      <div className={`sr-row sr-trow ${a ? "on" : ""}`} data-q={q}>
        <Link className="sr-bookcv" to={to} onClick={toBook} tabIndex={-1} aria-hidden="true">
          <Thumb url={b.coverUrl} color={b.coverColor} />
        </Link>
        <span className="sr-main">
          <span className="sr-title">
            <Link className="sr-booklink" to={to} onClick={toBook}>
              {b.title}
            </Link>{" "}
            <span className="sr-by">{b.authors.map((x) => x.name).join(", ")}</span>
          </span>
          {it.snippets.map((s, i) => (
            <PassageLink key={i} className="sr-passage" href={passageHref(b.id, q, s)}>
              <Snippet s={s} className="sr-snip" />
            </PassageLink>
          ))}
        </span>
        <span className="sr-tag">{it.chapters} {it.chapters === 1 ? "chapter" : "chapters"}</span>
      </div>
    ),
  };
}
