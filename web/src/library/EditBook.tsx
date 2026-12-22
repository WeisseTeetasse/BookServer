// Editing a book by hand (owner, 2026-12-22): a form for its details and a
// picker for its cover, in one dialog. The server keeps what was changed on
// top of the file's and Hardcover's details; this only shows and sends it.
import { useEffect, useRef, useState, type ClipboardEvent, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ApiError, absoluteUrl, type Book } from "../api/client";
import {
  useBookCovers,
  useBookDetails,
  useChooseCover,
  useUpdateBookDetails,
  type BookCoverOption,
  type BookDetailField,
  type BookDetails,
  type BookDetailValues,
  type DetailsChange,
} from "../api/details";
import { useJobs } from "../api/hooks";
import { keys } from "../api/keys";
import { useAuthors, useSeriesList } from "../api/library";
import { failed as loadFailed, reason } from "../api/queryClient";
import { useLanguages } from "../api/shelves";
import { Icon } from "./icons";
import { Dialog } from "./overlay";
import { Cover, languageName } from "./parts";
import "./edit.css";

type View = "details" | "cover";

/** The two links on the book page, and the dialog they open. */
export function EditBook({ b }: { b: Book }) {
  const [view, setView] = useState<View>();
  return (
    <>
      <button type="button" className="bp-lnk" onClick={() => setView("details")}>
        <Icon name="pencil" size={13} /> Edit details
      </button>
      <button type="button" className="bp-lnk" onClick={() => setView("cover")}>
        <Icon name="book" size={13} /> Change cover
      </button>
      {view && <EditDialog b={b} view={view} setView={setView} onClose={() => setView(undefined)} />}
    </>
  );
}

function EditDialog({ b, view, setView, onClose }: { b: Book; view: View; setView: (v: View) => void; onClose: () => void }) {
  const [dirty, setDirty] = useState(false);
  const [asking, setAsking] = useState(false);
  // The form stays mounted behind the covers, so nothing typed is lost.
  const [form, setForm] = useState(view === "details");
  const show = (v: View) => {
    if (v === "details") setForm(true);
    setView(v);
  };
  // Escape or a click beside the dialog must not throw away what was typed.
  const leave = () => {
    if (!dirty) return onClose();
    show("details");
    setAsking(true);
  };
  return (
    <Dialog title={view === "cover" ? "Choose a cover" : "Edit details"} onClose={leave} wide>
      <div className="ed">
        {form && (
          <div hidden={view !== "details"} inert={view !== "details"}>
            <Details b={b} onDirty={setDirty} onCover={() => show("cover")} onClose={onClose} />
          </div>
        )}
        {view === "cover" && <Covers b={b} back={form ? () => show("details") : undefined} onClose={leave} />}
        {asking && dirty && view === "details" && (
          <div className="ed-ask" role="alert">
            <span>Your changes are not saved yet.</span>
            <button type="button" className="btn-ghost" onClick={onClose}>
              Discard
            </button>
            <button type="button" className="btn-soft" autoFocus onClick={() => setAsking(false)}>
              Keep editing
            </button>
          </div>
        )}
      </div>
    </Dialog>
  );
}

// ---- details ----

/** What the form holds: text as typed. */
type Draft = {
  title: string;
  subtitle: string;
  authors: string[];
  seriesName: string;
  seriesIndex: string;
  description: string;
  publishedDate: string;
  pageCount: string;
  publisher: string;
  language: string;
  isbn: string;
};

const toDraft = (v: BookDetailValues): Draft => ({
  title: v.title ?? "",
  subtitle: v.subtitle ?? "",
  authors: v.authors?.length ? v.authors : [""],
  seriesName: v.series?.name ?? "",
  seriesIndex: v.series?.index != null ? String(v.series.index) : "",
  description: v.description ?? "",
  publishedDate: v.publishedDate ?? "",
  pageCount: v.pageCount ? String(v.pageCount) : "",
  publisher: v.publisher ?? "",
  language: v.language ?? "",
  isbn: v.isbn ?? "",
});

/** Each detail as the API takes it. */
const READ: { [F in BookDetailField]: (d: Draft) => BookDetailValues[F] } = {
  title: (d) => d.title,
  subtitle: (d) => d.subtitle,
  authors: (d) => d.authors.filter((a) => a.trim()),
  series: (d) => (d.seriesName.trim() ? { name: d.seriesName, ...(d.seriesIndex ? { index: Number(d.seriesIndex) } : {}) } : { name: "" }),
  description: (d) => d.description,
  publishedDate: (d) => d.publishedDate,
  pageCount: (d) => Number(d.pageCount || 0),
  publisher: (d) => d.publisher,
  language: (d) => d.language,
  isbn: (d) => d.isbn,
};
const FIELDS = Object.keys(READ) as BookDetailField[];

const differs = (f: BookDetailField, a: Draft, b: Draft) => JSON.stringify(READ[f](a)) !== JSON.stringify(READ[f](b));

/** The draft with one detail taken from another. */
const take = (f: BookDetailField, d: Draft, from: Draft): Draft =>
  f === "series" ? { ...d, seriesName: from.seriesName, seriesIndex: from.seriesIndex } : { ...d, [f]: from[f] };

function Details({ b, ...rest }: { b: Book; onDirty: (d: boolean) => void; onCover: () => void; onClose: () => void }) {
  const q = useBookDetails(b.id);
  if (loadFailed(q)) return <Failed what="The details could not be loaded" error={q.error} retry={() => void q.refetch()} onClose={rest.onClose} />;
  if (!q.data) return <div className="ed-wait" aria-busy="true" />;
  return <DetailsForm b={b} details={q.data} {...rest} />;
}

function DetailsForm({
  b,
  details,
  onDirty,
  onCover,
  onClose,
}: {
  b: Book;
  details: BookDetails;
  onDirty: (d: boolean) => void;
  onCover: () => void;
  onClose: () => void;
}) {
  const save = useUpdateBookDetails(b.id);
  const [before] = useState(() => toDraft(details.values));
  const [auto] = useState(() => toDraft(details.automatic));
  const [d, setD] = useState(before);
  const [resets, setResets] = useState<BookDetailField[]>([]);
  const [descriptions, setDescriptions] = useState(0); // counts resets: each starts a new text field
  const authors = useAuthors({ sort: "name" }).data?.items;
  const series = useSeriesList({ sort: "name" }).data?.items;

  const change: Required<DetailsChange> = { set: {}, reset: [] };
  for (const f of FIELDS) {
    if (resets.includes(f)) change.reset.push(f);
    else if (differs(f, d, before)) Object.assign(change.set, { [f]: READ[f](d) });
  }
  const dirty = change.reset.length > 0 || Object.keys(change.set).length > 0;
  useEffect(() => onDirty(dirty), [dirty, onDirty]);

  const set = (f: BookDetailField, p: Partial<Draft>) => {
    setD((x) => ({ ...x, ...p }));
    setResets((r) => r.filter((x) => x !== f));
  };
  const reset = (f: BookDetailField) => {
    setD((x) => take(f, x, auto));
    if (details.edited.includes(f)) setResets((r) => [...r, f]);
    if (f === "description") setDescriptions((n) => n + 1);
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!dirty) return onClose();
    save.mutate(change, { onSuccess: onClose });
  };
  /** The name of a detail, and the way back when it is set by hand. */
  const head = (f: BookDetailField, label: string) => (
    <span className="ed-h">
      <span id={`ed-${f}`}>{label}</span>
      {!resets.includes(f) && (details.edited.includes(f) || differs(f, d, before)) && (
        <button type="button" onClick={() => reset(f)} aria-label={`Reset ${label.toLowerCase()}`} title="Back to the automatic value">
          Edited · Reset
        </button>
      )}
    </span>
  );
  const text = (f: "title" | "subtitle" | "publishedDate" | "publisher" | "isbn", label: string, props?: { placeholder?: string; autoFocus?: boolean; required?: boolean }) => (
    <div className="fld">
      {head(f, label)}
      <input aria-labelledby={`ed-${f}`} value={d[f]} onChange={(e) => set(f, { [f]: e.target.value })} {...props} />
    </div>
  );

  return (
    <form className="ed-form" onSubmit={submit}>
      <button type="button" className="ed-cover" onClick={onCover}>
        <Cover url={b.coverUrl} color={b.coverColor} title={b.title} />
        <span>Change cover</span>
      </button>
      <div className="ed-main">
        {text("title", "Title", { autoFocus: true, required: true })}
        {text("subtitle", "Subtitle")}
        <div className="fld" role="group" aria-labelledby="ed-authors">
          {head("authors", "Authors")}
          {d.authors.map((a, i) => (
            <div className="ed-row" key={i}>
              <input
                aria-label={`Author ${i + 1}`}
                list="ed-author-names"
                value={a}
                onChange={(e) => set("authors", { authors: d.authors.with(i, e.target.value) })}
              />
              {d.authors.length > 1 && (
                <button type="button" className="ed-x" aria-label={`Remove author ${i + 1}`} onClick={() => set("authors", { authors: d.authors.toSpliced(i, 1) })}>
                  <Icon name="x" size={14} stroke={2.4} />
                </button>
              )}
            </div>
          ))}
          <button type="button" className="ed-add" onClick={() => set("authors", { authors: [...d.authors, ""] })}>
            <Icon name="plus" size={13} stroke={2.6} /> Add author
          </button>
        </div>
        <div className="fld" role="group" aria-labelledby="ed-series">
          {head("series", "Series")}
          <div className="ed-row">
            <input aria-label="Series name" list="ed-series-names" value={d.seriesName} onChange={(e) => set("series", { seriesName: e.target.value })} placeholder="None" />
            <input
              className="ed-num"
              aria-label="Number in the series"
              type="number"
              min={0}
              step="any"
              value={d.seriesIndex}
              onChange={(e) => set("series", { seriesIndex: e.target.value })}
              placeholder="No."
            />
          </div>
        </div>
      </div>
      <div className="fld ed-wide">
        {head("description", "Description")}
        <RichText key={descriptions} labelledBy="ed-description" html={d.description} onChange={(description) => set("description", { description })} />
      </div>
      <div className="ed-grid ed-wide">
        {text("publishedDate", "Published", { placeholder: "1968 or 1968-11-05" })}
        <div className="fld">
          {head("pageCount", "Pages")}
          <input aria-labelledby="ed-pageCount" type="number" min={0} step={1} value={d.pageCount} onChange={(e) => set("pageCount", { pageCount: e.target.value })} />
        </div>
        <div className="fld">
          {head("language", "Language")}
          <LanguageSelect value={d.language} onChange={(language) => set("language", { language })} />
        </div>
        {text("publisher", "Publisher")}
        {text("isbn", "ISBN")}
      </div>
      <datalist id="ed-author-names">{authors?.map((a) => <option key={a.id} value={a.name} />)}</datalist>
      <datalist id="ed-series-names">{series?.map((s) => <option key={s.id} value={s.name} />)}</datalist>
      <div className="ed-foot ed-wide">
        <p>What you change stays as you set it, also after a Hardcover sync. Nothing is sent to Hardcover.</p>
        {save.isError && (
          <p className="error" role="alert">
            {sentence(save.error)}
          </p>
        )}
        <div className="dlg-actions">
          <button type="button" className="btn-ghost" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn-dark" disabled={!dirty || save.isPending}>
            {save.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </div>
    </form>
  );
}

/**
 * The description as it looks on the page, bold and italics included (⌘B, ⌘I).
 * Uncontrolled: React must not rewrite the text under the cursor. Pasted text
 * comes in plain; the server sanitises whatever is sent.
 */
function RichText({ html, labelledBy, onChange }: { html: string; labelledBy: string; onChange: (html: string) => void }) {
  const [start] = useState(html);
  const el = useRef<HTMLDivElement>(null);
  // The browser may write the same HTML differently; only typing is a change.
  const asRead = useRef<string>(undefined);
  useEffect(() => {
    asRead.current = el.current!.innerHTML;
  }, []);
  const paste = (e: ClipboardEvent) => {
    e.preventDefault();
    document.execCommand("insertText", false, e.clipboardData.getData("text/plain"));
  };
  const format = (e: KeyboardEvent) => {
    const cmd = (e.metaKey || e.ctrlKey) && { b: "bold", i: "italic" }[e.key.toLowerCase()];
    if (!cmd) return;
    e.preventDefault();
    document.execCommand(cmd);
  };
  return (
    <div
      ref={el}
      className="ed-rich"
      role="textbox"
      aria-multiline="true"
      aria-labelledby={labelledBy}
      tabIndex={0}
      contentEditable
      suppressContentEditableWarning
      onInput={() => {
        const now = el.current!;
        onChange(now.innerHTML === asRead.current ? start : now.textContent?.trim() ? now.innerHTML : "");
      }}
      onKeyDown={format}
      onPaste={paste}
      dangerouslySetInnerHTML={{ __html: start }}
    />
  );
}

const COMMON = ["en", "de", "fr", "es", "it", "nl", "pt", "sv", "da", "nb", "fi", "pl", "cs", "ru", "ja", "zh"];

function LanguageSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const own = useLanguages().data?.map((l) => l.language) ?? [];
  const codes = [...new Set([...(value ? [value] : []), ...own, ...COMMON])];
  return (
    <select aria-labelledby="ed-language" value={value} onChange={(e) => onChange(e.target.value)}>
      <option value="">Unknown</option>
      {codes.map((c) => (
        <option key={c} value={c}>
          {languageName(c)}
        </option>
      ))}
    </select>
  );
}

// ---- covers ----

function Covers({ b, back, onClose }: { b: Book; back?: () => void; onClose: () => void }) {
  const qc = useQueryClient();
  const q = useBookCovers(b.id);
  const choose = useChooseCover(b.id);
  const jobs = useJobs().data?.items;
  const [failed, setFailed] = useState<string>();
  /** The cover being fetched: its URL ("" = automatic) and the job that does it. */
  const [busy, setBusy] = useState<{ url: string; job?: number }>();
  const job = busy?.job ? jobs?.find((j) => j.id === busy.job) : undefined;
  const end = job && job.status !== "queued" && job.status !== "running" ? job : undefined;

  useEffect(() => {
    if (!end) return;
    if (end.status !== "done") setFailed(end.error ? `The cover was not changed: ${end.error}.` : "The cover was not changed.");
    void qc.invalidateQueries({ queryKey: keys.bookCovers(b.id) }).then(() => setBusy(undefined));
  }, [end, qc, b.id]);

  const pick = (source: BookCoverOption["source"], url = "") => {
    setFailed(undefined);
    setBusy({ url });
    choose.mutate(
      { source, ...(source === "hardcover" ? { imageUrl: url } : {}) },
      {
        onSuccess: (j) => setBusy({ url, job: j.id }),
        onError: (e) => {
          setFailed(sentence(e));
          setBusy(undefined);
        },
      },
    );
  };

  if (loadFailed(q)) {
    const noToken = q.error instanceof ApiError && q.error.status === 409;
    return (
      <Failed
        what={noToken ? "Hardcover's covers need your Hardcover token (Settings, Hardcover sync)" : "Hardcover's covers could not be loaded"}
        error={noToken ? undefined : q.error}
        retry={() => void q.refetch()}
        onClose={onClose}
      />
    );
  }
  return (
    <div className="ed-covers">
      <p>
        {!q.data
          ? "Asking Hardcover for the covers of all editions…"
          : q.data.linked
            ? "Pick the one you like. It stays, also after a Hardcover sync."
            : "This book is not linked to Hardcover, so there are no other covers to choose from."}
      </p>
      {(failed || q.isError) && (
        <p className="error" role="alert">
          {failed ?? `This list may be out of date: ${reason(q.error)}.`}
        </p>
      )}
      <div className="ed-pics" aria-busy={!q.data}>
        {!q.data && Array.from({ length: 10 }, (_, i) => <span key={i} className="ed-pic sk" />)}
        {q.data?.items.map((o) => (
          <button
            key={o.source + o.url}
            type="button"
            className={`ed-pic ${o.current ? "on" : ""} ${busy?.url === o.url ? "busy" : ""}`}
            aria-pressed={o.current}
            disabled={!!busy}
            onClick={() => pick(o.source, o.url)}
          >
            <span className="ed-img">
              <img src={absoluteUrl(o.url)} alt="" loading="lazy" decoding="async" style={{ ["--ratio" as string]: o.width && o.height ? o.width / o.height : 2 / 3 }} />
              {busy?.url === o.url ? <em>Getting it…</em> : o.current && <em>Shown now</em>}
            </span>
            <b>{o.source === "file" ? "From the book file" : o.main ? "Hardcover’s main cover" : [o.format, o.year].filter(Boolean).join(" · ") || "Edition"}</b>
            <small>{[o.language, o.publisher].filter(Boolean).join(" · ")}</small>
            {o.width && o.height ? (
              <small>
                {o.width} × {o.height}
              </small>
            ) : null}
          </button>
        ))}
      </div>
      <div className="dlg-actions">
        {q.data && q.data.choice !== "automatic" && (
          <button type="button" className="btn-ghost ed-auto" disabled={!!busy} onClick={() => pick("automatic")}>
            Back to the automatic cover
          </button>
        )}
        {back && (
          <button type="button" className="btn-soft" onClick={back}>
            Back to the details
          </button>
        )}
        <button type="button" className="btn-dark" onClick={onClose}>
          Done
        </button>
      </div>
    </div>
  );
}

// ---- shared ----

const sentence = (e: unknown) => {
  const s = reason(e);
  return `${s[0].toUpperCase()}${s.slice(1)}.`;
};

function Failed({ what, error, retry, onClose }: { what: ReactNode; error?: unknown; retry: () => void; onClose: () => void }) {
  return (
    <>
      <p className="error" role="alert">
        {what}
        {error ? `: ${reason(error)}` : ""}.
      </p>
      <div className="dlg-actions">
        <button type="button" className="btn-ghost" onClick={onClose}>
          Close
        </button>
        <button type="button" className="btn-dark" onClick={retry}>
          Try again
        </button>
      </div>
    </>
  );
}
