// Shelf building blocks: the cover spread, the shelf picker (book page and
// multi-select), and the editor for new and existing shelves.
import { useMemo, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import type { CoverRef, ReadingStatus } from "../api/library";
import { useShownHere } from "../api/queryClient";
import {
  useCreateShelf,
  useLanguages,
  useShelfBooks,
  useShelves,
  useUpdateShelf,
  type Shelf,
  type ShelfFilter,
  type ShelfRef,
  type ShelfSort,
} from "../api/shelves";
import { useHardcoverLists } from "../api/home";
import { Icon } from "./icons";
import { Cover, STATUS } from "./parts";
import { Dialog } from "./overlay";
import "./shelves.css";

/**
 * Up to six covers standing in a soft arc over the first cover's colour,
 * like books spread out on a table. Grows apart on hover.
 */
export function ShelfSpread({ covers, size = "md" }: { covers: CoverRef[]; size?: "md" | "lg" }) {
  const shown = covers.slice(0, 6);
  const n = shown.length;
  return (
    <span className={`spread spread-${size} n${n}`} style={{ ["--cc" as string]: shown[0]?.color ?? undefined }}>
      {n === 0 && (
        <span className="spread-empty">
          <Icon name="shelf" size={size === "lg" ? 34 : 26} stroke={1.5} />
        </span>
      )}
      {shown.map((c, i) => {
        const mid = (n - 1) / 2;
        const off = n > 1 ? (i - mid) / mid : 0; // -1 .. 1
        return (
          <Cover
            key={c.bookId}
            url={c.url}
            color={c.color}
            style={{
              ["--o" as string]: off,
              ["--a" as string]: Math.abs(off),
              zIndex: 10 - Math.round(Math.abs(i - mid) * 2),
            }}
          />
        );
      })}
    </span>
  );
}

/** The sorts a shelf can show its books in. */
export function shelfSorts(kind: "manual" | "smart") {
  const all: { value: ShelfSort; label: string; order: "asc" | "desc" }[] = [
    { value: "shelf", label: "Your order", order: "asc" },
    { value: "added", label: "Recently added", order: "desc" },
    { value: "title", label: "Title", order: "asc" },
    { value: "author", label: "Author", order: "asc" },
    { value: "series", label: "Series", order: "asc" },
    { value: "published", label: "Year published", order: "desc" },
  ];
  return kind === "manual" ? all : all.filter((s) => s.value !== "shelf");
}

/**
 * Manual shelves with a tick for those the books are on; a click puts the
 * books on or takes them off. "New shelf" makes one with the books on it.
 */
export function ShelfPicker({
  bookIds,
  on,
  onDone,
}: {
  bookIds: number[];
  /** Shelves the book is on already (ticked; one book only). Undefined while they load. */
  on?: ShelfRef[];
  /** Several books: called once they are on the shelf (a failure keeps the picker open with the error). */
  onDone?: () => void;
}) {
  const shelves = useShelves();
  const change = useShelfBooks(useShownHere());
  const create = useCreateShelf();
  const [name, setName] = useState("");
  const manual = (shelves.data?.items ?? []).filter((s) => s.kind === "manual");
  const onIds = new Set((on ?? []).map((s) => s.id));
  const many = bookIds.length > 1;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const n = name.trim();
    if (!n) return;
    create.mutate({ name: n, kind: "manual", bookIds }, { onSuccess: () => (setName(""), many && onDone?.()) });
  };

  return (
    <div className="picker">
      <div className="picker-h">{many ? `Put ${bookIds.length} books on a shelf` : "Shelves"}</div>
      {(shelves.isPending || (!many && on === undefined)) && <div className="picker-empty">Loading…</div>}
      {!shelves.isPending && manual.length === 0 && <div className="picker-empty">No shelves yet. Name your first one below.</div>}
      <div className="picker-list">
        {manual.map((s) => {
          const checked = onIds.has(s.id);
          return (
            <button
              key={s.id}
              type="button"
              role="menuitemcheckbox"
              aria-checked={checked}
              className={checked ? "on" : ""}
              onClick={() => {
                change.mutate({ shelf: s, op: checked ? "remove" : "add", bookIds }, { onSuccess: () => many && onDone?.() });
              }}
              disabled={!many && on === undefined}
            >
              <span className="box">{checked && <Icon name="check" size={13} stroke={3} />}</span>
              <span className="nm">{s.name}</span>
              <span className="ct">{s.bookCount}</span>
            </button>
          );
        })}
      </div>
      <form className="picker-new" onSubmit={submit}>
        <Icon name="plus" size={15} stroke={2.3} />
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="New shelf" aria-label="Name of a new shelf" />
        {name.trim() && (
          <button type="submit" className="btn-sm" disabled={create.isPending}>
            Create
          </button>
        )}
      </form>
      {(create.error || change.error) && <p className="error small">{String(create.error ?? change.error)}</p>}
    </div>
  );
}

const RATINGS = [0, 1, 2, 3, 3.5, 4, 4.5, 5];
const ADDED = [0, 7, 30, 90, 365];
export const addedLabel = (d: number) =>
  !d ? "Any time" : d === 7 ? "Last week" : d === 30 ? "Last month" : d === 90 ? "Last 3 months" : d === 365 ? "Last year" : `Last ${d} days`;

/** The extra library filters: rating, language, when added, on a Hardcover list. Shared by the library and smart shelves. */
export function ExtraFilterFields({
  f,
  set,
}: {
  f: { minRating?: number; language?: string; addedWithinDays?: number; hardcoverListId?: number };
  set: (patch: { minRating?: number; language?: string; addedWithinDays?: number; hardcoverListId?: number }) => void;
}) {
  const langs = useLanguages();
  const lists = useHardcoverLists();
  const listGone = !!f.hardcoverListId && !!lists.data && !lists.data.some((l) => l.id === f.hardcoverListId);
  const langNames = useMemo(() => {
    try {
      return new Intl.DisplayNames(undefined, { type: "language" });
    } catch {
      return undefined;
    }
  }, []);
  const langLabel = (l: string) => {
    try {
      return langNames?.of(l) ?? l.toUpperCase();
    } catch {
      return l.toUpperCase();
    }
  };
  return (
    <>
      <label className="fld">
        <span>Your rating</span>
        <select value={f.minRating ?? 0} onChange={(e) => set({ minRating: Number(e.target.value) || undefined })}>
          {RATINGS.map((r) => (
            <option key={r} value={r}>
              {r ? `${r} stars or more` : "Any rating"}
            </option>
          ))}
        </select>
      </label>
      <label className="fld">
        <span>Language</span>
        <select value={f.language ?? ""} onChange={(e) => set({ language: e.target.value || undefined })}>
          <option value="">Any language</option>
          {f.language && !langs.data?.some((l) => l.language === f.language) && <option value={f.language}>{langLabel(f.language)}</option>}
          {langs.data?.map((l) => (
            <option key={l.language} value={l.language}>
              {langLabel(l.language)} ({l.bookCount})
            </option>
          ))}
        </select>
      </label>
      <label className="fld">
        <span>Added</span>
        <select value={f.addedWithinDays ?? 0} onChange={(e) => set({ addedWithinDays: Number(e.target.value) || undefined })}>
          {[...new Set([...ADDED, f.addedWithinDays ?? 0])].map((d) => (
            <option key={d} value={d}>
              {addedLabel(d)}
            </option>
          ))}
        </select>
      </label>
      {(!!lists.data?.length || !!f.hardcoverListId) && (
        <label className="fld">
          <span>On Hardcover list</span>
          <select value={f.hardcoverListId ?? 0} onChange={(e) => set({ hardcoverListId: Number(e.target.value) || undefined })}>
            <option value={0}>Any or none</option>
            {f.hardcoverListId && !lists.data && <option value={f.hardcoverListId}>…</option>}
            {listGone && <option value={f.hardcoverListId}>A list that is gone</option>}
            {lists.data?.map((l) => (
              <option key={l.id} value={l.id}>
                {l.name}
                {l.own ? "" : " (followed)"}
              </option>
            ))}
          </select>
        </label>
      )}
    </>
  );
}

/**
 * Makes a new shelf or changes one. A smart shelf's rule is edited here too;
 * `filter` and `sort` prefill a new smart shelf (from the library's filters).
 */
export function ShelfEditor({
  shelf,
  initial,
  onClose,
}: {
  shelf?: Shelf;
  initial?: { kind?: "manual" | "smart"; filter?: ShelfFilter; sort?: ShelfSort; order?: "asc" | "desc"; name?: string; bookIds?: number[] };
  onClose: () => void;
}) {
  const nav = useNavigate();
  const create = useCreateShelf();
  const update = useUpdateShelf(shelf?.id ?? 0, useShownHere());
  const shelves = useShelves();
  const [kind, setKind] = useState<"manual" | "smart">(shelf?.kind ?? initial?.kind ?? "manual");
  const [name, setName] = useState(shelf?.name ?? initial?.name ?? "");
  const [desc, setDesc] = useState(shelf?.description ?? "");
  const [filter, setFilter] = useState<ShelfFilter>(shelf?.filter ?? initial?.filter ?? {});
  const patch = (p: Partial<ShelfFilter>) => setFilter((f) => ({ ...f, ...p }));
  const err = create.error ?? update.error;
  const others = (shelves.data?.items ?? []).filter((s) => s.id !== shelf?.id);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    const clean = Object.fromEntries(Object.entries(filter).filter(([, v]) => v !== undefined && v !== "" && v !== 0)) as ShelfFilter;
    if (shelf) {
      update.mutate(
        { name: name.trim(), description: desc.trim(), ...(shelf.kind === "smart" ? { filter: clean } : {}) },
        { onSuccess: onClose },
      );
    } else {
      create.mutate(
        {
          name: name.trim(),
          description: desc.trim() || undefined,
          kind,
          ...(kind === "smart" ? { filter: clean, sort: initial?.sort === "shelf" ? undefined : initial?.sort, order: initial?.order } : {}),
          ...(kind === "manual" && initial?.bookIds ? { bookIds: initial.bookIds } : {}),
        },
        {
          onSuccess: (s) => {
            onClose();
            nav(`/shelves/${s.id}`);
          },
        },
      );
    }
  };

  return (
    <Dialog title={shelf ? "Edit shelf" : kind === "smart" ? "New smart shelf" : "New shelf"} onClose={onClose} wide={kind === "smart"}>
      <form className="sform" onSubmit={submit}>
        {!shelf && (
          <div className="kinds" role="radiogroup" aria-label="Kind of shelf">
            <button type="button" role="radio" aria-checked={kind === "manual"} className={kind === "manual" ? "on" : ""} onClick={() => setKind("manual")}>
              <Icon name="shelf" size={20} stroke={1.8} />
              <b>Shelf</b>
              <small>The books you put on it, in your order</small>
            </button>
            <button type="button" role="radio" aria-checked={kind === "smart"} className={kind === "smart" ? "on" : ""} onClick={() => setKind("smart")}>
              <Icon name="sparkle" size={20} stroke={1.8} />
              <b>Smart shelf</b>
              <small>Every book that matches, always up to date</small>
            </button>
          </div>
        )}
        <label className="fld">
          <span>Name</span>
          <input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder={kind === "smart" ? "e.g. Loved it" : "e.g. Comfort reads"} required />
        </label>
        <label className="fld">
          <span>Description</span>
          <textarea value={desc} onChange={(e) => setDesc(e.target.value)} rows={2} placeholder="Optional" />
        </label>
        {kind === "smart" && (
          <div className="srule" role="group" aria-label="Books that match all of these">
            <div className="srule-h">Books that match all of these</div>
            <label className="fld wide">
              <span>Words in title, author or series</span>
              <input value={filter.q ?? ""} onChange={(e) => patch({ q: e.target.value || undefined })} placeholder="Anything" />
            </label>
            <label className="fld">
              <span>Reading status</span>
              <select value={filter.status ?? ""} onChange={(e) => patch({ status: (e.target.value || undefined) as ReadingStatus | undefined })}>
                <option value="">Any status</option>
                {STATUS.map((s) => (
                  <option key={s.key} value={s.key}>
                    {s.label}
                  </option>
                ))}
              </select>
            </label>
            <ExtraFilterFields f={filter} set={patch} />
            <label className="fld wide">
              <span>On another shelf</span>
              <select value={filter.shelfId ?? 0} onChange={(e) => patch({ shelfId: Number(e.target.value) || undefined })}>
                <option value={0}>Any shelf</option>
                {others.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </select>
            </label>
            {(filter.authorId || filter.seriesId) && (
              <div className="fld fchips wide">
                <span>Also</span>
                {filter.authorId && (
                  <button type="button" className="chip" onClick={() => patch({ authorId: undefined })} title="Remove">
                    One author <Icon name="x" size={12} stroke={2.4} />
                  </button>
                )}
                {filter.seriesId && (
                  <button type="button" className="chip" onClick={() => patch({ seriesId: undefined })} title="Remove">
                    One series <Icon name="x" size={12} stroke={2.4} />
                  </button>
                )}
              </div>
            )}
          </div>
        )}
        {err && <p className="error small">{String(err)}</p>}
        <div className="dlg-actions">
          <button type="button" className="btn-ghost" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn-dark" disabled={!name.trim() || create.isPending || update.isPending}>
            {shelf ? "Save" : "Create shelf"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
