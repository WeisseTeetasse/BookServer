import { Link } from "react-router";
import { useHardcoverList, useHardcoverLists, type HardcoverList, type HardcoverListEntry } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, bookHref, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";
import "./upnext.css";

// Books from one of the person's Hardcover lists, in list order. Books in the
// library open their book page; the others open on hardcover.app.

type Opts = { listId: number };

/** The chosen list, or a list called "Up next" (else the first own list) when none is chosen yet. */
function pickList(lists: HardcoverList[] | undefined, id: number) {
  if (!lists?.length) return undefined;
  return (
    lists.find((l) => l.id === id) ??
    (id ? undefined : (lists.find((l) => /up ?next/i.test(l.name)) ?? lists.find((l) => l.own) ?? lists[0]))
  );
}

function Entry({ e, n: place, ranked, arranging }: { e: HardcoverListEntry; n: number; ranked: boolean; arranging: boolean }) {
  const b = e.book;
  const cap = (
    <span className="strip-cap">
      <b>{b.title}</b>
      <small>{b.authors.join(", ")}</small>
    </span>
  );
  const n = ranked && <span className="un-n">{place}</span>;
  if (e.libraryBook) {
    return (
      <Link to={bookHref(e.libraryBook.id)} className="strip-item" tabIndex={arranging ? -1 : 0} title={b.title}>
        <span className="un-c">
          <BookCover book={e.libraryBook} />
          {n}
        </span>
        {cap}
      </Link>
    );
  }
  return (
    <a
      href={b.url}
      target="_blank"
      rel="noreferrer"
      className="strip-item un-away"
      tabIndex={arranging ? -1 : 0}
      title={`${b.title} (not in your library, opens Hardcover)`}
    >
      <span className="un-c">
        <span className="bc">
          {b.imageUrl ? <img src={b.imageUrl} alt="" loading="lazy" decoding="async" draggable={false} /> : <span className="bc-none">{b.title}</span>}
        </span>
        {n}
      </span>
      {cap}
    </a>
  );
}

function UpNext({ opts, arranging }: WidgetProps<Opts>) {
  const lists = useHardcoverLists();
  const list = pickList(lists.data, Number(opts.listId) || 0);
  const detail = useHardcoverList(list?.id ?? 0);
  const entries = detail.data?.books ?? [];

  let body;
  if (lists.isPending || (list && detail.isPending)) body = <WidgetLoading />;
  else if (lists.isError) body = <WidgetEmpty title="Hardcover is not connected">Connect it in Settings to see your lists.</WidgetEmpty>;
  else if (!list)
    body = (
      <WidgetEmpty icon="list" title="No list to show">
        {lists.data?.length ? "The chosen list is gone. Pick another in this widget's settings." : "Make a list on Hardcover and it shows up here."}
      </WidgetEmpty>
    );
  else if (entries.length === 0) body = <WidgetEmpty title="This list is empty">Add books to “{list.name}” on Hardcover.</WidgetEmpty>;
  else
    body = (
      <div className="strip un">
        {entries.map((e, i) => (
          <Entry key={e.book.id} e={e} n={i + 1} ranked={list.ranked} arranging={arranging} />
        ))}
      </div>
    );

  const owned = entries.filter((e) => e.libraryBook).length;
  return (
    <>
      <WidgetHeader icon="list" title={list?.name ?? "Up next"}>
        {entries.length > 0 && (
          <span className="un-own" title="Books on the list that are in your library">
            {owned} of {entries.length} in library
          </span>
        )}
        {list && <MoreLink to="/settings/hardcover">Hardcover</MoreLink>}
      </WidgetHeader>
      {body}
    </>
  );
}

function ListPicker({ opts, setOpts }: { opts: Opts; setOpts: (p: Partial<Opts>) => void }) {
  const lists = useHardcoverLists();
  const current = pickList(lists.data, Number(opts.listId) || 0);
  return (
    <label>
      List
      <select
        value={opts.listId ? String(opts.listId) : ""}
        onChange={(e) => setOpts({ listId: Number(e.target.value) || 0 })}
        disabled={!lists.data?.length}
      >
        <option value="">{current && !opts.listId ? `Automatic (${current.name})` : "Automatic"}</option>
        {lists.data?.map((l) => (
          <option key={l.id} value={l.id}>
            {l.name} · {l.booksCount}
            {l.own ? "" : " (followed)"}
          </option>
        ))}
      </select>
    </label>
  );
}

export default defineWidget<Opts>({
  type: "upnext",
  name: "Up next",
  desc: "Books from one of your Hardcover lists",
  icon: "list",
  size: { w: 6, h: 4, minW: 3, minH: 3 },
  multi: true,
  defaults: { listId: 0 },
  Settings: ListPicker,
  Component: UpNext,
});
