// Kobo eReaders: add a device, copy its sync address, the setup steps, the
// store proxy switch, when an opened book counts as being read, and the KEPUB conversion state. Everything comes from
// GET /api/kobo; the page only shows it.
import { useEffect, useState } from "react";
import { Link } from "react-router";
import {
  useAddKobo,
  useConvertKepubs,
  useKobo,
  useKoboSettings,
  useRemoveKobo,
  useResetKobo,
  useUpdateKobo,
  type KoboDevice,
  type KoboSettings,
  type KoboWebHighlights,
} from "../api/kobo";
import { useImportKoboDB } from "../api/highlights";
import { KoboActivity } from "./KoboActivity";
import { ago } from "./time";
import { copyText } from "../components/clipboard";
import "./kobo.css";

export function KoboPage() {
  const { data, isPending, error } = useKobo();
  const add = useAddKobo();
  const settings = useKoboSettings();
  const [name, setName] = useState("");

  return (
    <div className="kobo-page">
      <div className="toolbar">
        <h1>Kobo</h1>
        <form
          className="kobo-add"
          onSubmit={(e) => {
            e.preventDefault();
            add.mutate(name.trim() || "Kobo", { onSuccess: () => setName("") });
          }}
        >
          <input className="search" placeholder="Name, e.g. Libra Colour" value={name} onChange={(e) => setName(e.target.value)} />
          <button className="btn" disabled={add.isPending}>
            Add a Kobo
          </button>
        </form>
      </div>
      {error && <p className="error">Could not load the Kobo settings.</p>}

      <div className="kobo-grid">
        <section className="kobo-devices">
          {!isPending && data?.devices.length === 0 && (
            <div className="card kobo-empty">
              <h2>No Kobo yet</h2>
              <p className="muted">Add your Kobo to get its sync address, then follow the steps on the right.</p>
            </div>
          )}
          {data?.devices.map((d) => <DeviceCard key={d.id} device={d} />)}
          <KoboActivity />
        </section>

        <aside className="kobo-side">
          <div className="card">
            <h2>Set up a Kobo</h2>
            <ol className="kobo-steps">{data?.setupSteps.map((s, i) => <li key={i}>{s}</li>)}</ol>
          </div>

          <div className="card" id="setting-kobo.proxyStore">
            <h2>Kobo store</h2>
            <label className="kobo-switch">
              <input
                type="checkbox"
                checked={data?.settings.proxyStore ?? true}
                disabled={!data}
                onChange={(e) => data && settings.mutate({ ...data.settings, proxyStore: e.target.checked })}
              />
              <span>Keep the Kobo store working</span>
            </label>
            <p className="muted small">
              On: your Kobo account, the store, purchases and Kobo Plus keep working, and your store books sync next to the
              library. Off: only the library's books; no Kobo account needed.
            </p>
          </div>

          <div className="card">
            <h2>Opening a book</h2>
            <Minutes
              id="setting-kobo.readingMinutes"
              label="A new book becomes Reading after"
              value={data?.settings.readingMinutes}
              onChange={(readingMinutes) => data && settings.mutate({ ...data.settings, readingMinutes })}
            />
            <Minutes
              id="setting-kobo.rereadMinutes"
              label="Ask whether I am rereading after"
              value={data?.settings.rereadMinutes}
              onChange={(rereadMinutes) => data && settings.mutate({ ...data.settings, rereadMinutes })}
            />
            <p className="muted small">
              Counted per day. Anything shorter is only a look: the book keeps its status, nothing goes to Hardcover, and the
              time and pages are left out of the stats. Once a book counts as being read, that day's reading counts too.
            </p>
          </div>

          <div className="card" id="setting-kobo.highlights">
            <h2>Highlights</h2>
            <label className="kobo-switch">
              <input
                type="checkbox"
                checked={data?.settings.highlights ?? true}
                disabled={!data}
                onChange={(e) => data && settings.mutate({ ...data.settings, highlights: e.target.checked })}
              />
              <span>Collect highlights, notes and bookmarks</span>
            </label>
            <p className="muted small">
              On: what you highlight on the Kobo shows up under <Link to="/highlights">Highlights</Link> and on each book's
              page after the next sync. Nothing changes on the Kobo.
            </p>
            {data && <WebHighlights settings={data.settings} state={data.webHighlights} onChange={(s) => settings.mutate({ ...data.settings, ...s })} />}
            <KoboImport />
          </div>

          {data && <KepubCard kepub={data.kepub} />}
        </aside>
      </div>
    </div>
  );
}

type WebChoice = Pick<KoboSettings, "webHighlights" | "webHighlightsBookId">;

/** Whether highlights made in the web reader go to the Kobo, and how far they are. */
function WebHighlights({ settings: s, state, onChange }: { settings: KoboSettings; state: KoboWebHighlights; onChange: (c: WebChoice) => void }) {
  const mode = s.webHighlights ?? "off";
  const book = mode === "book" ? s.webHighlightsBookId : undefined;
  const possible = s.proxyStore && s.highlights !== false;
  const progress = [
    state.waiting > 0 && `${state.waiting} waiting for the next sync`,
    state.sent > 0 && `${state.sent} sent`,
    state.onKobo > 0 && `${state.onKobo} on the Kobo`,
  ].filter(Boolean);
  return (
    <div className="kobo-web" id="setting-kobo.webHighlights">
      <label>
        <span>Send web reader highlights to the Kobo</span>
        <select
          value={mode === "book" ? String(book) : mode}
          disabled={!possible && mode === "off"}
          onChange={(e) => {
            const v = e.target.value;
            onChange(v === "off" || v === "all" ? { webHighlights: v, webHighlightsBookId: undefined } : { webHighlights: "book", webHighlightsBookId: Number(v) });
          }}
        >
          <option value="off">Off</option>
          <option value="all">All books</option>
          {(state.books.length > 0 || mode === "book") && (
            <optgroup label="Only one book">
              {state.books.map((b) => (
                <option key={b.bookId} value={b.bookId}>
                  {b.title}
                </option>
              ))}
              {mode === "book" && !state.books.some((b) => b.bookId === book) && <option value={String(book)}>A book without web highlights</option>}
            </optgroup>
          )}
        </select>
      </label>
      <p className="muted small">
        {possible
          ? "They arrive with the Kobo's next sync, through your Kobo account. Highlights you made on the Kobo stay as they are."
          : "This needs “Keep the Kobo store working” and “Collect highlights, notes and bookmarks” to be on."}
      </p>
      {mode !== "off" && progress.length > 0 && <p className="small">{progress.join(" · ")}</p>}
      {mode !== "off" && state.failed > 0 && (
        <p className="error small">
          {state.failed} could not be sent{state.problem && `: ${state.problem}`}.
        </p>
      )}
      {state.stopped && <p className="error small">Turned off by itself. {state.stopped}</p>}
    </div>
  );
}

/** The most minutes the server takes (a look is counted per day). */
const MAX_MINUTES = 240;

/** Minutes, saved once the field is left or Enter pressed. An empty field or a number out of range goes back to what it was. */
function Minutes({ id, label, value, onChange }: { id: string; label: string; value?: number; onChange: (n: number) => void }) {
  const [text, setText] = useState("");
  useEffect(() => setText(value === undefined ? "" : String(value)), [value]);
  const done = () => {
    const n = Number(text);
    if (text.trim() === "" || !Number.isInteger(n) || n < 1 || n > MAX_MINUTES) setText(value === undefined ? "" : String(value));
    else if (n !== value) onChange(n);
  };
  return (
    <label className="kobo-minutes" id={id}>
      <span>{label}</span>
      <input
        className="kobo-num"
        type="number"
        inputMode="numeric"
        min={1}
        max={MAX_MINUTES}
        disabled={value === undefined}
        value={text}
        onChange={(e) => setText(e.target.value)}
        onBlur={done}
        onKeyDown={(e) => e.key === "Enter" && done()}
      />
      <span className="muted">min</span>
    </label>
  );
}

function DeviceCard({ device: d }: { device: KoboDevice }) {
  const update = useUpdateKobo();
  const reset = useResetKobo();
  const remove = useRemoveKobo();
  const [pick, setPick] = useState(0);
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");
  const endpoint = d.apiEndpoints[Math.min(pick, d.apiEndpoints.length - 1)] ?? "";
  const line = `api_endpoint=${endpoint}`;

  return (
    <div className="card kobo-device">
      <div className="kobo-device-head">
        <input
          className="kobo-name"
          defaultValue={d.name}
          aria-label="Name"
          onBlur={(e) => {
            const v = e.target.value.trim();
            if (v && v !== d.name) update.mutate({ id: d.id, name: v });
          }}
        />
        <span className="muted small">
          {d.lastSyncAt ? `Last sync ${ago(d.lastSyncAt)}` : "Never synced"} · {d.bookCount} books on it
        </span>
      </div>

      <div className="card-label">Line for Kobo eReader.conf</div>
      <div className="kobo-endpoint">
        <code>{line}</code>
        <button
          className="btn"
          onClick={() => {
            void copyText(line).then((ok) => {
              setCopied(ok ? "ok" : "failed");
              window.setTimeout(() => setCopied(""), 1500);
            });
          }}
        >
          {copied === "ok" ? "Copied" : copied === "failed" ? "Copy failed" : "Copy"}
        </button>
      </div>
      {d.apiEndpoints.length > 1 && (
        <div className="kobo-hosts small">
          <span className="muted">Address:</span>
          {d.apiEndpoints.map((e, i) => (
            <button key={e} className={`chip ${i === pick ? "on" : ""}`} onClick={() => setPick(i)}>
              {new URL(e).host}
            </button>
          ))}
        </div>
      )}
      <p className="muted small">Keep this address private: anyone who has it can download your books.</p>

      <div className="kobo-actions">
        <button
          className="link-btn"
          onClick={() => {
            if (confirm(`Send every book to ${d.name} again on its next sync, including books you removed on it?`)) reset.mutate(d.id);
          }}
        >
          Send all books again
        </button>
        <button
          className="link-btn"
          onClick={() => {
            if (confirm(`Remove ${d.name}? Its sync address stops working. Books stay in the library.`)) remove.mutate(d.id);
          }}
        >
          Remove
        </button>
      </div>
    </div>
  );
}

function KepubCard({ kepub }: { kepub: { books: number; ready: number; pending: number; failed: { bookId: number; title: string; error: string }[] } }) {
  const convert = useConvertKepubs();
  return (
    <div className="card">
      <h2>KEPUB conversion</h2>
      <p className="muted small">Every book is converted for the Kobo right after it is added, and again when its details change.</p>
      <div className="kobo-counts">
        <div>
          <div className="card-value">{kepub.ready}</div>
          <div className="card-label">Ready</div>
        </div>
        <div>
          <div className="card-value">{kepub.pending}</div>
          <div className="card-label">Waiting</div>
        </div>
        <div>
          <div className="card-value">{kepub.failed.length}</div>
          <div className="card-label">Failed</div>
        </div>
      </div>
      {kepub.failed.length > 0 && (
        <ul className="kobo-failed small">
          {kepub.failed.map((f) => (
            <li key={f.bookId}>
              <Link to={`/books/${f.bookId}`}>{f.title}</Link>
              <span className="muted"> — {f.error} (sent as EPUB)</span>
            </li>
          ))}
        </ul>
      )}
      <button
        className="link-btn"
        disabled={convert.isPending}
        onClick={() => {
          if (confirm("Convert every book again? This runs in the background.")) convert.mutate(true);
        }}
      >
        Convert all again
      </button>
    </div>
  );
}


/** One-time import of highlights already on the Kobo, from its database file. */
function KoboImport() {
  const imp = useImportKoboDB();
  return (
    <div className="kobo-import">
      <p className="muted small">
        Highlights you made before, and older times of day you read (for Stats, Habits; new ones come with each sync): connect the Kobo by USB and upload <code>.kobo/KoboReader.sqlite</code> from its drive.
      </p>
      <label className="btn kobo-import-btn">
        {imp.isPending ? "Importing…" : "Import from KoboReader.sqlite"}
        <input
          type="file"
          accept=".sqlite,.db,application/x-sqlite3"
          hidden
          disabled={imp.isPending}
          onChange={(e) => {
            const f = e.target.files?.[0];
            if (f) imp.mutate(f);
            e.target.value = "";
          }}
        />
      </label>
      {imp.isError && <p className="error small">{String(imp.error.message)}</p>}
      {imp.data && (
        <p className="small">
          Imported {imp.data.imported} from {imp.data.books} {imp.data.books === 1 ? "book" : "books"}
          {imp.data.skipped > 0 && `, ${imp.data.skipped} skipped (already here or hidden)`}
          {imp.data.unmatchedBooks > 0 && `; ${imp.data.unmatchedBooks} book(s) on the Kobo are not in the library`}.
          {imp.data.sessions > 0 && ` ${imp.data.sessions.toLocaleString()} new reading times.`}
        </p>
      )}
    </div>
  );
}
