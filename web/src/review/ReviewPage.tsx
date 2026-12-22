// /review: the shared review queue, one book at a time. Duplicates are shown
// side by side; books finished on the Kobo ask for stars and a review, old ones
// opened there whether they are read again; uncertain Hardcover matches show the book next to its
// candidates and a Hardcover search. Decisions are optimistic: the next item
// appears at once and the server confirms in the background. The next item's
// data and covers are fetched ahead, so moving on never waits.
import { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { absoluteUrl, api, unwrap, type Book, type BookSummary } from "../api/client";
import { keys } from "../api/keys";
import type { SeenValue } from "../api/hcsync";
import { useBook } from "../api/library";
import {
  KIND_DUPLICATE,
  KIND_GONE,
  KIND_MATCH,
  KIND_RATE,
  KIND_REREAD,
  prefetchHardcoverMatch,
  useReviewQueue,
  useResolveReview,
  StaleDecisionError,
  wasStale,
  type ReviewItem,
} from "../api/review";
import { failed as loadFailed, reason } from "../api/queryClient";
import { Icon } from "../library/icons";
import { Cover, Empty, statusLabel } from "../library/parts";
import { MatchReview } from "./MatchReview";
import { RateReview } from "./RateReview";
import { RereadReview } from "./RereadReview";
import { ConflictReview, KIND_CONFLICT } from "../settings/ConflictReview";
import "../settings/settings.css";
import { MetadataSettingsButton } from "./MetadataSettings";
import "../library/library.css";
import "./review.css";

const FILTERS = [
  { key: "", label: "All" },
  { key: KIND_RATE, label: "To rate" },
  { key: KIND_REREAD, label: "Rereads" },
  { key: KIND_DUPLICATE, label: "Duplicates" },
  { key: `${KIND_MATCH},${KIND_GONE}`, label: "Hardcover" },
  { key: KIND_CONFLICT, label: "Sync conflicts" },
] as const;

const SHOWN: string[] = [KIND_RATE, KIND_REREAD, KIND_DUPLICATE, KIND_MATCH, KIND_GONE, KIND_CONFLICT];

export function ReviewPage() {
  const [params, setParams] = useSearchParams();
  const kind = params.get("kind") ?? "";
  // The server picks the kinds, so the first items of another kind never
  // hide the ones asked for (BS-37). Another filter's items are not shown
  // while this one loads.
  const queue = useReviewQueue(kind || SHOWN.join(","));
  const { data: page, isPlaceholderData } = queue;
  const data = isPlaceholderData ? undefined : page;
  const items = useMemo(() => data?.items ?? [], [data]);
  // The item shown, by id: one that comes back after a failed decision must
  // not push away the one being worked on. `pos` is for when it is gone.
  const [cur, setCur] = useState<{ id?: number; pos: number }>({ pos: 0 });
  const found = cur.id === undefined ? -1 : items.findIndex((i) => i.id === cur.id);
  const at = found >= 0 ? found : Math.min(cur.pos, Math.max(0, items.length - 1));
  const item = items[at];
  const resolve = useResolveReview();
  // Items whose last decision was not saved, and why.
  const [failed, setFailed] = useState<ReadonlyMap<number, string>>(new Map());

  // Decided: the next item (after the last one, the first) is shown at once.
  const decide: Decide = (action, choice, seen, done) => {
    if (!item) return;
    const id = item.id;
    setFailed((m) => new Map([...m].filter(([k]) => k !== id)));
    resolve
      .mutateAsync(
        { id, title: item.book.title, action, choice, seen, done },
        // Refused as out of date: the item is back in its place, show it again.
        { onError: (e) => e instanceof StaleDecisionError && setCur({ id, pos: at }) },
      )
      .catch((e) => {
        // Every decision's own failure, also when later ones came first. The
        // item is back in the queue; the one shown now stays.
        if (!(e instanceof StaleDecisionError)) setFailed((m) => new Map(m).set(id, reason(e)));
      });
    const last = at >= items.length - 1;
    const next = items[last ? 0 : at + 1];
    setCur({ id: next.id === id ? undefined : next.id, pos: last ? 0 : at });
  };
  const go = (d: number) => {
    if (!items.length) return;
    const pos = (at + d + items.length) % items.length;
    setCur({ id: items[pos].id, pos });
  };

  usePrefetch(items[(at + 1) % Math.max(1, items.length)]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (t.closest("input, textarea, select, [contenteditable]") || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "ArrowRight") go(1);
      else if (e.key === "ArrowLeft") go(-1);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });

  // "All" is every kind this page shows (the same ones the list holds).
  const count = (k: string) => (k ? k.split(",") : SHOWN).reduce((n, kk) => n + (data?.byKind[kk] ?? 0), 0);
  return (
    <div className="lib rv">
      <header className="lib-head rv-head">
        <div className="lib-title">
          <h1>Review</h1>
          {data && <span className="lib-total">{count("") === 0 ? "nothing waiting" : `${count("")} waiting`}</span>}
        </div>
        <nav className="seg" aria-label="Show">
          {FILTERS.map((f) => (
            <button
              key={f.key}
              type="button"
              className={kind === f.key ? "on" : ""}
              onClick={() => {
                setParams(f.key ? { kind: f.key } : {}, { replace: true });
                setCur({ pos: 0 });
              }}
            >
              {f.label}
              <span className="n">{count(f.key)}</span>
            </button>
          ))}
        </nav>
        <span className="grow" />
        <MetadataSettingsButton />
        {items.length > 1 && (
          <div className="rv-pager">
            <button type="button" className="ibtn" onClick={() => go(-1)} title="Previous (←)">
              <Icon name="left" size={16} stroke={2.3} />
            </button>
            <span>
              {at + 1} of {items.length}
            </span>
            <button type="button" className="ibtn" onClick={() => go(1)} title="Skip for now (→)">
              <Icon name="right" size={16} stroke={2.3} />
            </button>
          </div>
        )}
      </header>

      {loadFailed(queue) ? (
        <Empty icon="alert" title="The review queue could not be loaded">
          It will load again when the server answers.
        </Empty>
      ) : !data ? (
        <div className="rv-card rv-loading" />
      ) : !item ? (
        <AllDone filtered={!!kind && count("") > 0} />
      ) : (
        <div className="rv-card" key={item.id}>
          {failed.has(item.id) && (
            <p className="rv-failed" role="status">
              Your last decision on this book was not saved: {failed.get(item.id)}. Please decide again.
            </p>
          )}
          {item.kind === KIND_DUPLICATE ? (
            <DuplicateReview item={item} decide={decide} skip={items.length > 1 ? () => go(1) : undefined} />
          ) : item.kind === KIND_RATE ? (
            <RateReview item={item} decide={decide} skip={items.length > 1 ? () => go(1) : undefined} />
          ) : item.kind === KIND_REREAD ? (
            <RereadReview item={item} decide={decide} skip={items.length > 1 ? () => go(1) : undefined} />
          ) : item.kind === KIND_CONFLICT ? (
            <ConflictReview item={item} stale={wasStale(resolve, item.id)} decide={(a, seen) => decide(a, undefined, seen)} skip={items.length > 1 ? () => go(1) : undefined} />
          ) : (
            <MatchReview item={item} decide={decide} skip={items.length > 1 ? () => go(1) : undefined} />
          )}
        </div>
      )}
    </div>
  );
}

function AllDone({ filtered }: { filtered: boolean }) {
  return (
    <div className="rv-done">
      <span className="rv-done-ic">
        <Icon name="check" size={30} stroke={2.4} />
      </span>
      <h2>{filtered ? "Nothing of this kind waiting" : "All caught up"}</h2>
      <p>
        Books you finished or opened again on the Kobo, suspected duplicates from uploads and books Hardcover could not place on its own
        show up here, one at a time.
      </p>
      <Link className="lnk" to="/library">
        Back to the library
      </Link>
    </div>
  );
}

/** Fetches the next item's details and covers while the current one is shown. */
function usePrefetch(next: ReviewItem | undefined) {
  const qc = useQueryClient();
  useEffect(() => {
    if (!next) return;
    const preload = (url?: string, full = false) => {
      if (url) new Image().src = absoluteUrl(full ? `${url}${url.includes("?") ? "&" : "?"}size=full` : url);
    };
    if (next.kind === KIND_MATCH || next.kind === KIND_GONE) {
      preload(next.book.coverUrl, true);
      void prefetchHardcoverMatch(qc, next.book.id).then(() => {
        const m = qc.getQueryData<{ candidates: { book: { imageUrl?: string } }[] }>(keys.hcMatch(next.book.id));
        m?.candidates.slice(0, 5).forEach((c) => c.book.imageUrl && (new Image().src = c.book.imageUrl));
      });
    } else {
      for (const b of [next.book, next.otherBook]) {
        if (!b) continue;
        preload(b.coverUrl, true);
        void qc.prefetchQuery({
          queryKey: keys.book(b.id),
          queryFn: async () => unwrap(await api.GET("/books/{bookId}", { params: { path: { bookId: b.id } } })),
        });
      }
    }
  }, [next?.id, qc]); // eslint-disable-line react-hooks/exhaustive-deps
}

// ---- duplicates ----

const REASONS: Record<string, string> = {
  sameHardcoverBook: "Both link to the same Hardcover book.",
  sameIsbn: "Both have the same ISBN.",
  sameTitleAuthor: "Both have the same title and author.",
};

const fmtSize = (n: number) => (n > 1e6 ? `${(n / 1e6).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1e3))} kB`);
const fmtDate = (s?: string) =>
  s ? new Date(s).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }) : undefined;

function facts(b: Book | BookSummary): [string, string | undefined][] {
  const full = b as Book;
  const epub = full.files?.find((f) => f.format === "epub");
  return [
    ["Series", b.series ? `${b.series.name}${b.series.index != null ? ` · ${b.series.index}` : ""}` : undefined],
    ["Published", full.publishedDate],
    ["Publisher", full.publisher],
    ["ISBN", full.isbn],
    ["Pages", full.pageCount ? full.pageCount.toLocaleString() : undefined],
    ["Language", full.language?.toUpperCase()],
    ["File", epub ? `EPUB · ${fmtSize(epub.size)}` : undefined],
    ["Added", fmtDate(b.addedAt)],
    ["Reading", b.status !== "want" ? statusLabel(b.status) : undefined],
  ];
}

function DuplicateReview({
  item,
  decide,
  skip,
}: {
  item: ReviewItem;
  decide: (action: string) => void;
  skip?: () => void;
}) {
  const fresh = useBook(item.book.id).data ?? item.book;
  const old = useBook(item.otherBook?.id ?? 0).data ?? item.otherBook;
  if (!old) {
    // The book it looked like is gone; only "keep both" makes sense.
    return (
      <div className="rv-solo">
        <p>The book this upload looked like is no longer in the library.</p>
        <button type="button" className="btn-dark" onClick={() => decide("keepBoth")}>
          Keep it
        </button>
      </div>
    );
  }
  const editionFacts = (f: ReviewItem["edition"]) =>
    f ? [f.reading ? "Reading data" : "No reading data", f.highlights + " highlights", f.shelves + " manual shelves"].join(" · ") : undefined;
  const a = facts(old);
  const b = facts(fresh);
  a.push(["Library", editionFacts(item.otherEdition)]);
  b.push(["Library", editionFacts(item.edition)]);
  const shownKeys = a.map(([k]) => k).filter((_, i) => a[i][1] || b[i][1]);
  const val = (rows: [string, string | undefined][], k: string) => rows.find(([x]) => x === k)?.[1];
  const differs = (k: string) => k !== "Added" && k !== "File" && val(a, k) !== val(b, k);

  return (
    <>
      <p className="rv-lead">
        <Icon name="stack" size={18} />
        <span>
          <b>Is this the same book?</b> {REASONS[item.reason ?? ""] ?? "They look alike."}
        </span>
      </p>
      <div className="rv-spread rv-dup">
        {[
          { label: "In your library", b: old, rows: a },
          { label: "Newer edition", b: fresh, rows: b },
        ].map(({ label, b, rows }) => (
          <section key={label} className="rv-page" style={{ ["--cc" as string]: b.coverColor ?? "#8c7f6a" }}>
            <span className="kick">{label}</span>
            <Link to={`/books/${b.id}`} className="rv-cover" title="Open the book">
              <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
            </Link>
            <h2>{b.title}</h2>
            <p className="by">{b.authors.map((x) => x.name).join(", ") || "Unknown author"}</p>
            <dl className="rv-facts">
              {shownKeys.map((k) => (
                <div key={k} className={differs(k) ? "diff" : ""}>
                  <dt>{k}</dt>
                  <dd>{val(rows, k) ?? "–"}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
      <p>Keeping one combines shelves and uses the latest reading state. The original library entry stays.</p>
      {!!item.edition?.highlights && <p role="alert">Keeping one permanently deletes the newer entry’s highlights, even if you use its file.</p>}
      {(item.otherEdition?.highlights || item.otherEdition?.reading || item.edition?.reading) ?
        <p>Changing files can move Kobo positions and highlight anchors.</p> : null}
      {item.edition?.linked && <p>Deleting the last link also removes the Hardcover entry, including reads and yearly goal credit. Lists and quotes stay.</p>}
      <div className="rv-choices">
        <Choice icon="x" title="Keep the one I had" onClick={() => decide("keepOld")}>
          The upload is removed.
        </Choice>
        <Choice icon="upload" title="Keep the new edition" onClick={() => decide("replaceOld")}>
          Replace the original file and cover with the newer edition.
        </Choice>
        <Choice icon="stack" title="Keep both editions" onClick={() => decide("keepBoth")}>
          For a shared Hardcover record, only the first linked edition syncs reading data.
        </Choice>
        {skip && (
          <button type="button" className="rv-skip" onClick={skip}>
            Decide later
          </button>
        )}
      </div>
    </>
  );
}

/** Decides the item shown; `done` runs once the server has taken the decision. */
export type Decide = (action: string, choice?: number | null, seen?: SeenValue[], done?: () => void) => void;

export function Choice({
  icon,
  title,
  children,
  onClick,
  primary,
  disabled,
}: {
  icon: Parameters<typeof Icon>[0]["name"];
  title: string;
  children?: React.ReactNode;
  onClick: () => void;
  primary?: boolean;
  disabled?: boolean;
}) {
  return (
    <button type="button" className={`rv-choice ${primary ? "primary" : ""}`} onClick={onClick} disabled={disabled}>
      <Icon name={icon} size={18} stroke={2.2} />
      <span>
        <b>{title}</b>
        {children && <small>{children}</small>}
      </span>
    </button>
  );
}
