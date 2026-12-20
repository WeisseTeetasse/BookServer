// Shelves (feat/shelves): the Shelves tab of the library (/library/shelves),
// one shelf (/shelves/:id), the multi-select action bar, and a book's
// shelves on its page.
import { useCallback, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useParams, useSearchParams } from "react-router";
import { useDeleteBooks, useLibraryCounts, type BookSort, type ReadingStatus } from "../api/library";
import {
  describeFilter,
  useDeleteShelf,
  useOrderShelves,
  useShelf,
  useBookShelves,
  useShelfBooks,
  useShelves,
  useUpdateShelf,
  type Shelf,
  type ShelfFilter,
  type ShelfSort,
} from "../api/shelves";
import { useHardcoverLists } from "../api/home";
import { reason, useShownHere } from "../api/queryClient";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../api/client";
import { CoverGrid, dragPreview } from "./CoverGrid";
import { Icon } from "./icons";
import { Empty, STATUS } from "./parts";
import { Dialog, Popover, useOnHide } from "./overlay";
import { Toolbar } from "./LibraryPage";
import { ExtraFilterFields, ShelfEditor, ShelfPicker, ShelfSpread, shelfSorts } from "./ShelfParts";
import type { Selection } from "./selection";
import { useSelection } from "./selection";
import "./library.css";
import "./shelves.css";

const STATUS_BLURB: Record<ReadingStatus, string> = {
  want: "Everything you have not started",
  reading: "On your nightstand",
  read: "Done and dusted",
  dnf: "Put aside for now",
};

export function ShelvesTab() {
  const { data, isPending, isError, error, isPlaceholderData } = useShelves();
  const order = useOrderShelves();
  // "New shelf" from search arrives with { newShelf: "manual" } in the location state.
  const loc = useLocation();
  const [editor, setEditor] = useState<null | "manual" | "smart">(
    () => (loc.state as { newShelf?: "manual" | "smart" } | null)?.newShelf ?? null,
  );
  const [drag, setDrag] = useState<{ id: number; over?: number; after?: boolean } | null>(null);
  const items = data?.items ?? [];
  const lists = useHardcoverLists(items.some((s) => s.filter?.hardcoverListId));

  const drop = (target: number, after: boolean) => {
    if (!drag || drag.id === target) return setDrag(null);
    const ids = items.map((s) => s.id).filter((i) => i !== drag.id);
    const at = ids.indexOf(target) + (after ? 1 : 0);
    ids.splice(at, 0, drag.id);
    order.mutate(ids);
    setDrag(null);
  };

  return (
    <>
      <div className="lib-bar">
        <span className="muted">{data ? `${items.length} ${items.length === 1 ? "shelf" : "shelves"}` : ""}</span>
        <span className="grow" />
        <button type="button" className="btn-soft" onClick={() => setEditor("smart")}>
          <Icon name="sparkle" size={16} />
          New smart shelf
        </button>
        <button type="button" className="btn-soft" onClick={() => setEditor("manual")}>
          <Icon name="plus" size={16} stroke={2.4} />
          New shelf
        </button>
      </div>
      {isError && <p className="error">{String(error)}</p>}

      {!isPending && items.length === 0 && (
        <div className="shelf-first">
          <ShelfSpread covers={data?.statuses.flatMap((s) => s.covers).slice(0, 6) ?? []} />
          <div>
            <b>Make your first shelf</b>
            <p>
              Gather books the way you think about them: a shelf you fill by hand, in your own order, or a smart shelf that
              collects every book matching a few rules. Shelves show up on your Kobo as collections.
            </p>
            <div className="row">
              <button type="button" className="btn-dark" onClick={() => setEditor("manual")}>
                <Icon name="plus" size={16} stroke={2.4} />
                New shelf
              </button>
              <button type="button" className="btn-soft" onClick={() => setEditor("smart")}>
                <Icon name="sparkle" size={16} />
                New smart shelf
              </button>
            </div>
          </div>
        </div>
      )}

      <div className={`shelves ${isPlaceholderData ? "stale" : ""}`}>
        {items.map((s) => (
          <Link
            key={s.id}
            to={`/shelves/${s.id}`}
            className={`shelf-card ${drag?.id === s.id ? "dragging" : ""} ${drag?.over === s.id ? (drag.after ? "drop-after" : "drop-before") : ""}`}
            draggable
            onDragStart={(e) => {
              e.dataTransfer.effectAllowed = "move";
              e.dataTransfer.setData("text/plain", String(s.id));
              dragPreview(e);
              setDrag({ id: s.id });
            }}
            onDragOver={(e) => {
              if (!drag) return;
              e.preventDefault();
              const r = e.currentTarget.getBoundingClientRect();
              const after = e.clientX > r.left + r.width / 2;
              if (drag.over !== s.id || drag.after !== after) setDrag({ ...drag, over: s.id, after });
            }}
            onDrop={(e) => {
              e.preventDefault();
              const r = e.currentTarget.getBoundingClientRect();
              drop(s.id, e.clientX > r.left + r.width / 2);
            }}
            onDragEnd={() => setDrag(null)}
          >
            <ShelfSpread covers={s.covers} />
            <span className="shelf-meta">
              <b>
                {s.kind === "smart" && <Icon name="sparkle" size={14} className="smart-ic" />}
                {s.name}
              </b>
              <small>
                {s.bookCount} {s.bookCount === 1 ? "book" : "books"}
                {s.readCount > 0 && ` · ${s.readCount} read`}
              </small>
              {(s.description || s.kind === "smart") && <i>{s.description || describeFilter(s.filter, { list: lists.data?.find((l) => l.id === s.filter?.hardcoverListId)?.name })}</i>}
            </span>
          </Link>
        ))}
      </div>

      {data && (
        <>
          <h3 className="shelves-h">Reading status</h3>
          <div className="shelves">
            {data.statuses.map((st) => {
              const meta = STATUS.find((x) => x.key === st.status)!;
              return (
                <Link key={st.status} to={`/library?status=${st.status}`} className="shelf-card builtin">
                  <ShelfSpread covers={st.covers} />
                  <span className="shelf-meta">
                    <b>
                      <Icon name={meta.icon} size={14} className="smart-ic" />
                      {meta.label}
                    </b>
                    <small>
                      {st.bookCount} {st.bookCount === 1 ? "book" : "books"}
                    </small>
                    <i>{STATUS_BLURB[st.status]}</i>
                  </span>
                </Link>
              );
            })}
          </div>
        </>
      )}

      {editor && <ShelfEditor initial={{ kind: editor }} onClose={() => setEditor(null)} />}
    </>
  );
}

function Back() {
  const nav = useNavigate();
  return (
    <button type="button" className="back" onClick={() => (history.length > 1 ? nav(-1) : nav("/library/shelves"))}>
      <Icon name="left" size={15} stroke={2.3} />
      Back
    </button>
  );
}

/** The names a smart shelf's rule refers to (author, series, another shelf). */
function useFilterNames(s?: Shelf) {
  const f = s?.filter;
  const shelves = useShelves();
  const author = useQuery({
    queryKey: ["books", "author", f?.authorId ?? 0],
    queryFn: async () => unwrap(await api.GET("/authors/{authorId}", { params: { path: { authorId: f!.authorId! } } })),
    enabled: !!f?.authorId,
  });
  const series = useQuery({
    queryKey: ["books", "seriesOne", f?.seriesId ?? 0],
    queryFn: async () => unwrap(await api.GET("/series/{seriesId}", { params: { path: { seriesId: f!.seriesId! } } })),
    enabled: !!f?.seriesId,
  });
  const lists = useHardcoverLists(!!f?.hardcoverListId);
  return {
    list: lists.data?.find((l) => l.id === f?.hardcoverListId)?.name,
    author: author.data?.name,
    series: series.data?.name,
    shelf: f?.shelfId ? shelves.data?.items.find((x) => x.id === f.shelfId)?.name : undefined,
  };
}

export function ShelfPage() {
  const id = Number(useParams().shelfId);
  const [confirmDel, setConfirmDel] = useState(false);
  const del = useDeleteShelf(useShownHere(confirmDel)); // the dialog shows its error while open
  // While it is being deleted the shelf is not asked for again: the server's
  // `shelves` event comes before the page is left, and the shelf is gone then.
  const shelf = useShelf(id, !del.isPending && !del.isSuccess);
  const s = shelf.data;
  const update = useUpdateShelf(id);
  
  const move = useShelfBooks();
  const nav = useNavigate();
  const [sp, setSp] = useSearchParams();
  const status = (sp.get("status") as ReadingStatus | null) ?? undefined;
  const counts = useLibraryCounts({ shelfId: id });
  const sel = useSelection();
  const [editing, setEditing] = useState(false);
  const names = useFilterNames(s);

  if (shelf.isError) {
    return (
      <div className="lib">
        <Back />
        <Empty icon="shelf" title="This shelf does not exist (any more)">
          <Link className="lnk" to="/library/shelves">
            All shelves
          </Link>
        </Empty>
      </div>
    );
  }

  const kind = s?.kind ?? "manual";
  const sorts = shelfSorts(kind);
  const sort = (s?.sort ?? (kind === "manual" ? "shelf" : "added")) as ShelfSort;
  const order = s?.order ?? "asc";
  // The toolbar's sort changes the shelf itself (it is how the shelf shows,
  // here and on the home widget); the status filter only this view.
  const f = {
    q: "",
    sort: sort as BookSort,
    order,
    status,
    update: (patch: Record<string, string | undefined>) => {
      if ("status" in patch) {
        setSp(
          (p) => {
            const n = new URLSearchParams(p);
            if (patch.status) n.set("status", patch.status);
            else n.delete("status");
            return n;
          },
          { replace: true },
        );
      }
      if (patch.sort) {
        const def = sorts.find((x) => x.value === patch.sort)?.order ?? "asc";
        update.mutate({ sort: patch.sort as ShelfSort, order: def });
      } else if (patch.order) {
        update.mutate({ order: patch.order as "asc" | "desc" });
      }
    },
  };
  const canReorder = kind === "manual" && sort === "shelf" && !status;

  return (
    <div className="lib">
      <header className="grp-head shelf-head">
        <ShelfSpread covers={s?.covers ?? []} size="lg" />
        <div className="shelf-head-t">
          <Back />
          <div className="kick">
            {kind === "smart" ? (
              <>
                <Icon name="sparkle" size={12} stroke={2.2} /> Smart shelf
              </>
            ) : (
              "Shelf"
            )}
          </div>
          <h1>{s?.name ?? " "}</h1>
          {s?.description && <p className="shelf-desc">{s.description}</p>}
          {s && (
            <p className="by">
              {s.bookCount} {s.bookCount === 1 ? "book" : "books"}
              {s.readCount > 0 && `, ${s.readCount} read`}
            </p>
          )}
          {s?.kind === "smart" && (
            <button type="button" className="rule-chip" onClick={() => setEditing(true)} title="Change the rule">
              <Icon name="sliders" size={14} />
              {describeFilter(s.filter, names)}
            </button>
          )}
        </div>
        <span className="grow" />
        {s && (
          <div className="shelf-actions">
            <button type="button" className="btn-soft" onClick={() => setEditing(true)}>
              <Icon name="pencil" size={15} />
              Edit
            </button>
            <button type="button" className="ibtn" onClick={() => {
                if (!del.isPending) del.reset(); // not the error of an earlier try
                setConfirmDel(true);
              }} aria-label="Delete shelf" title="Delete shelf">
              <Icon name="trash" size={16} />
            </button>
          </div>
        )}
      </header>

      <Toolbar
        f={f}
        total={counts.data?.total}
        byStatus={counts.data?.status}
        sorts={sorts as { value: BookSort; label: string; order: "asc" | "desc" }[]}
        extra={<SelectButton sel={sel} />}
      />
      {canReorder && s && s.bookCount > 1 && !sel.active && <p className="hint">Drag covers to change the order.</p>}

      <CoverGrid
        filter={{ shelfId: id, sort: sort as BookSort, order, status }}
        select={sel}
        reorder={canReorder && s ? (bookIds, before) => move.mutate({ shelf: s, op: "move", bookIds, before }) : undefined}
        empty={
          status ? (
            <Empty icon="search" title="None of these here">
              <button className="lnk" onClick={() => f.update({ status: undefined })}>
                Show the whole shelf
              </button>
            </Empty>
          ) : kind === "smart" ? (
            <Empty icon="sparkle" title="No book matches yet">
              New books that match the rule appear here on their own.{" "}
              <button className="lnk" onClick={() => setEditing(true)}>
                Change the rule
              </button>
            </Empty>
          ) : (
            <Empty icon="shelf" title="An empty shelf">
              Use “Add to shelf” on a book’s page, or pick several books in the{" "}
              <Link className="lnk" to="/library">
                library
              </Link>{" "}
              with Select.
            </Empty>
          )
        }
      />

      {s && <SelectionBar sel={sel} removeFrom={kind === "manual" ? s : undefined} />}
      {editing && s && <ShelfEditor shelf={s} onClose={() => setEditing(false)} />}
      {confirmDel && s && (
        <Dialog title={`Delete “${s.name}”?`} label="Delete shelf" role="alertdialog" onClose={() => setConfirmDel(false)}>
          <p className="muted">
            The shelf goes away{kind === "manual" ? "; its books stay in your library" : ""}. On your Kobo the collection
            disappears at the next sync.
          </p>
          {del.isError && (
            <p className="error" role="alert">
              The shelf was not deleted: {reason(del.error)}
            </p>
          )}
          <div className="dlg-actions">
            <button type="button" className="btn-ghost" data-autofocus onClick={() => setConfirmDel(false)}>
              Keep it
            </button>
            <button
              type="button"
              className="btn-dark danger"
              disabled={del.isPending}
              onClick={() => del.mutate(s.id, { onSuccess: () => nav("/library/shelves", { replace: true }) })}
            >
              {del.isPending ? "Deleting…" : "Delete shelf"}
            </button>
          </div>
        </Dialog>
      )}
    </div>
  );
}

export function SelectButton({ sel }: { sel: Selection }) {
  return (
    <button
      type="button"
      className={`btn-soft ${sel.active ? "on" : ""}`}
      onClick={() => (sel.active ? sel.stop() : sel.start())}
      aria-pressed={sel.active}
    >
      <Icon name="select" size={16} />
      {sel.active ? "Done" : "Select"}
    </button>
  );
}

/** Floats at the bottom while selecting: what is picked, and what to do with it. */
export function SelectionBar({ sel, removeFrom }: { sel: Selection; removeFrom?: Shelf }) {
  const btn = useRef<HTMLButtonElement>(null);
  const [picker, setPicker] = useState(false);
  useOnHide(useCallback(() => setPicker(false), []));
  const change = useShelfBooks();
  const del = useDeleteBooks();
  if (!sel.active) return null;
  const ids = [...sel.ids];
  const n = ids.length;
  return (
    <div className="selbar glass" role="toolbar" aria-label="Selected books">
      <b>{n === 0 ? "Pick books" : `${n} selected`}</b>
      <small>{n === 0 ? "Click covers; shift-click picks a range" : ""}</small>
      <span className="grow" />
      <button ref={btn} type="button" className="btn-dark" disabled={n === 0} onClick={() => setPicker((p) => !p)}>
        <Icon name="shelf" size={16} />
        Add to shelf
      </button>
      {removeFrom && (
        <button
          type="button"
          className="btn-soft"
          disabled={n === 0 || change.isPending}
          onClick={() => {
            // They stay picked until they are off the shelf; what was picked meanwhile stays.
            change.mutate({ shelf: removeFrom, op: "remove", bookIds: ids, done: () => sel.set(ids, false) });
          }}
        >
          <Icon name="minus" size={16} stroke={2.4} />
          Take off this shelf
        </button>
      )}
      <button
        type="button"
        className="btn-soft btn-del"
        disabled={n === 0 || del.isPending}
        onClick={() => {
          const what = n === 1 ? "this book" : `these ${n} books`;
          if (!confirm(`Delete ${what} from the library? Their files, reading history and highlights are removed and can't be brought back. Your Kobo drops them on its next sync; Hardcover is not changed.`)) return;
          del.mutate(ids, { onSuccess: () => sel.stop() });
        }}
      >
        <Icon name="trash" size={16} />
        Delete
      </button>
      {del.isError && <small className="error">{String(del.error)}</small>}
      {n > 0 && (
        <button type="button" className="btn-ghost" onClick={sel.clear}>
          Clear
        </button>
      )}
      <button type="button" className="ibtn" onClick={sel.stop} aria-label="Stop selecting" title="Done">
        <Icon name="x" size={16} stroke={2.4} />
      </button>
      {picker && n > 0 && (
        <Popover anchor={btn.current} onClose={() => setPicker(false)} width={300}>
          <SelectionShelfPicker
            bookIds={ids}
            onDone={() => {
              setPicker(false);
              sel.stop();
            }}
          />
        </Popover>
      )}
    </div>
  );
}

/**
 * The selection bar's shelf picker. One picked book works like the book page
 * (ticks for its shelves; a click puts it on or takes it off); several books
 * are put on the shelf that is clicked.
 */
function SelectionShelfPicker({ bookIds, onDone }: { bookIds: number[]; onDone: () => void }) {
  const one = bookIds.length === 1;
  const mine = useBookShelves(bookIds[0], one);
  const on = one ? mine.data?.filter((s) => s.kind === "manual") : undefined;
  if (one && mine.isError) {
    return (
      <div className="picker">
        <p className="error small">{String(mine.error)}</p>
        <button type="button" className="btn-sm" onClick={() => void mine.refetch()}>
          Try again
        </button>
      </div>
    );
  }
  return <ShelfPicker bookIds={bookIds} on={on} onDone={onDone} />;
}

/** On the book page: the shelves the book is on, and Add to shelf. */
/** "Filters" on the library: rating, language, when added and Hardcover list (kept in the URL). */
export function FiltersButton({
  f,
}: {
  f: { minRating?: number; language?: string; addedWithinDays?: number; hardcoverListId?: number; update: (p: Record<string, string | undefined>) => void };
}) {
  const btn = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  useOnHide(useCallback(() => setOpen(false), []));
  const n = [f.minRating, f.language, f.addedWithinDays, f.hardcoverListId].filter(Boolean).length;
  return (
    <>
      <button ref={btn} type="button" className={`btn-soft ${n ? "on" : ""}`} onClick={() => setOpen((o) => !o)} aria-expanded={open}>
        <Icon name="sliders" size={16} />
        Filters{n > 0 && <span className="n">{n}</span>}
      </button>
      {open && (
        <Popover anchor={btn.current} onClose={() => setOpen(false)} width={290} className="pop-form">
          <ExtraFilterFields
            f={f}
            set={(p) =>
              f.update({
                ...("minRating" in p ? { rating: p.minRating ? String(p.minRating) : undefined } : {}),
                ...("language" in p ? { lang: p.language } : {}),
                ...("addedWithinDays" in p ? { added: p.addedWithinDays ? String(p.addedWithinDays) : undefined } : {}),
                ...("hardcoverListId" in p ? { hclist: p.hardcoverListId ? String(p.hardcoverListId) : undefined } : {}),
              })
            }
          />
          {n > 0 && (
            <button type="button" className="lnk" onClick={() => f.update({ rating: undefined, lang: undefined, added: undefined, hclist: undefined })}>
              Clear filters
            </button>
          )}
        </Popover>
      )}
    </>
  );
}

/** Saves what the library (or an author's or series' page) shows as a smart shelf. */
export function SaveSmartShelfButton({ filter, sort, order }: { filter: ShelfFilter; sort?: BookSort; order?: "asc" | "desc" }) {
  const [open, setOpen] = useState(false);
  useOnHide(useCallback(() => setOpen(false), []));
  return (
    <>
      <button type="button" className="btn-soft" onClick={() => setOpen(true)} title="Keep these filters as a smart shelf">
        <Icon name="sparkle" size={16} />
        Save as shelf
      </button>
      {open && (
        <ShelfEditor
          initial={{ kind: "smart", filter, sort: sort === "shelf" ? undefined : (sort as ShelfSort | undefined), order }}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
