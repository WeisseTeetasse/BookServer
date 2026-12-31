import { Link } from "react-router";
import { useHomeList, useHomeListSources, type HomeListBook } from "../../api/home";
import { Icon } from "../../components/Icon";
import { defineWidget, maxOpt, type WidgetProps } from "../types";
import { BookCover, bookHref, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import "./hclist.css";

// The books of one Hardcover list, or of the Want to read status, in list
// order. Several can be on the board, each with its own list. Books in the
// library open their book page; the others are only listed (Hardcover cover
// and title). Replaces the "Up next" widget: its layouts are moved over in
// home/layout.ts. All choices (the automatic list, order, ownership) are the
// server's: GET /home/hardcover-lists and /home/hardcover-list.

type Opts = { source: string; max?: number };

/** Books asked for when "max books" is empty: more than any width shows without scrolling. */
const AS_MANY_AS_FIT = 40;

function Entry({ e, ranked, arranging }: { e: HomeListBook; ranked: boolean; arranging: boolean }) {
  const cap = (
    <span className="strip-cap">
      <b>{e.title}</b>
      <small>{e.authors.join(", ")}</small>
    </span>
  );
  const n = ranked && <span className="hl-n">{e.position}</span>;
  if (e.libraryBook) {
    return (
      <Link to={bookHref(e.libraryBook.id)} className="strip-item" tabIndex={arranging ? -1 : 0} title={e.title}>
        <span className="hl-c">
          <BookCover book={e.libraryBook} />
          {n}
        </span>
        {cap}
      </Link>
    );
  }
  return (
    <div className="strip-item hl-away" title={`${e.title} (not in your library)`}>
      <span className="hl-c">
        <span className="bc">
          {e.imageUrl ? (
            <img src={e.imageUrl} alt="" loading="lazy" decoding="async" draggable={false} referrerPolicy="no-referrer" />
          ) : (
            <span className="bc-none">{e.title}</span>
          )}
        </span>
        {n}
      </span>
      {cap}
    </div>
  );
}

function HardcoverList({ opts, arranging }: WidgetProps<Opts>) {
  const max = maxOpt(opts);
  const sources = useHomeListSources();
  const list = useHomeList(String(opts.source ?? ""), max || AS_MANY_AS_FIT);
  const data = list.data;
  const src = data?.source;

  let body;
  if (list.isPending) body = <WidgetLoading />;
  else if (failed(list)) body = <WidgetError onRetry={list.refetch} />;
  else if (data === null)
    body = (
      <WidgetEmpty icon="list" title="This list is gone">
        Pick another list in this widget's settings.
      </WidgetEmpty>
    );
  else if (!data || data.total === 0)
    body =
      sources.data && !sources.data.connected ? (
        <WidgetEmpty icon="list" title="Hardcover is not connected">
          Connect it in Settings to see your lists.
        </WidgetEmpty>
      ) : (
        <WidgetEmpty icon="list" title="Nothing here yet">
          {src?.kind === "list" ? `Add books to “${src.name}” on Hardcover.` : "Books you want to read on Hardcover show up here."}
        </WidgetEmpty>
      );
  else {
    // Books not in the library are no links: the row takes the focus, so the arrow keys can scroll to them.
    const focusable = data.books.some((e) => !e.libraryBook) && { tabIndex: 0, role: "group", "aria-label": src?.name };
    body = (
      <div className={`strip hl ${src?.ranked ? "hl-ranked" : ""}`} {...focusable}>
        {data.books.map((e) => (
          <Entry key={e.hardcoverBookId} e={e} ranked={!!src?.ranked} arranging={arranging} />
        ))}
      </div>
    );
  }

  return (
    <>
      <WidgetHeader icon="list" title={src?.name ?? "Hardcover list"}>
        {data && data.total > 0 && (
          <span className="hl-own" title="Books on the list that are in your library">
            {data.owned} of {data.total} in library
          </span>
        )}
        {src?.url && (
          <a className="wh-more" href={src.url} target="_blank" rel="noreferrer" tabIndex={arranging ? -1 : 0}>
            Hardcover
            <Icon name="external" size={13} stroke={2.2} />
          </a>
        )}
      </WidgetHeader>
      {body}
    </>
  );
}

function SourcePicker({ opts, setOpts }: { opts: Opts; setOpts: (p: Partial<Opts>) => void }) {
  const q = useHomeListSources();
  const items = q.data?.items ?? [];
  const auto = items.find((x) => x.key === q.data?.automatic);
  const current = String(opts.source ?? "");
  const known = !current || items.some((x) => x.key === current);
  return (
    <label>
      List
      <select value={current} onChange={(e) => setOpts({ source: e.target.value })} disabled={q.isPending}>
        <option value="">{auto ? `Automatic (${auto.name})` : "Automatic"}</option>
        {!known && <option value={current}>A list that is gone</option>}
        {items.map((x) => (
          <option key={x.key} value={x.key}>
            {x.name} · {x.booksCount}
            {x.own ? "" : " (followed)"}
          </option>
        ))}
      </select>
    </label>
  );
}

export default defineWidget<Opts>({
  type: "hclist", // stored in layouts: never rename
  name: "Hardcover list",
  desc: "Books from one of your Hardcover lists, or Want to read",
  icon: "list",
  size: { w: 8, h: 4 },
  multi: true,
  max: {},
  defaults: { source: "" },
  Settings: SourcePicker,
  title: (o) => (o.source === "status:want" ? "Want to read" : "Hardcover list"),
  Component: HardcoverList,
});
