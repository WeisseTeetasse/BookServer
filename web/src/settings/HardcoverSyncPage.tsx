// Hardcover two-way sync: the rules (every one a setting), what a sync
// would do under them, conflicts, and what the sync did. All logic is on
// the server; this page only shows and edits.
import { HardcoverAccount } from "./HardcoverAccount";
import { useJobTasks } from "../api/hooks";
import { useMemo, useState } from "react";
import { Link } from "react-router";
import {
  seenValues,
  useHardcoverConnection,
  useOneSided,
  useRefreshHardcover,
  useRunSync,
  useSaveSyncSettings,
  useSyncConflicts,
  useSyncLog,
  useSyncPreview,
  useSyncStatus,
  useShownRules,
  type SyncChange,
  type SyncDirection,
  type SyncSettings,
} from "../api/hcsync";
import { useResolveReview, useReviewQueue, wasStale } from "../api/review";
import { StaleNote } from "./ConflictReview";
import "./settings.css";

type Opt<T extends string> = { value: T; label: string };

function Segmented<T extends string>({ value, options, onChange, disabled }: {
  value: T; options: Opt<T>[]; onChange: (v: T) => void; disabled?: boolean;
}) {
  return (
    <div className={"seg" + (disabled ? " seg-off" : "")} role="radiogroup">
      {options.map((o) => (
        <button key={o.value} role="radio" aria-checked={o.value === value}
          className={o.value === value ? "on" : ""} disabled={disabled} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

function Switch({ on, onChange, label }: { on: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <button className={"switch" + (on ? " on" : "")} role="switch" aria-checked={on} aria-label={label} onClick={() => onChange(!on)}>
      <span />
    </button>
  );
}

const DIRS: Opt<SyncDirection>[] = [
  { value: "both", label: "Both ways" },
  { value: "toHardcover", label: "To Hardcover" },
  { value: "fromHardcover", label: "From Hardcover" },
  { value: "off", label: "Off" },
];

const FIELDS: { key: "status" | "progress" | "rating" | "dates" | "lists"; label: string; hint: string }[] = [
  { key: "status", label: "Reading status", hint: "Want to read, Reading, Read, DNF. Hardcover's Paused counts as Reading." },
  { key: "progress", label: "Reading progress", hint: "Comes only from your Kobo, so it can only go to Hardcover. One exception: a book you are reading that has no progress here yet takes Hardcover's once. Off stops both. Hardcover stores pages, so it needs the edition's page count." },
  { key: "rating", label: "Rating", hint: "Half stars." },
  { key: "dates", label: "Start and finish dates", hint: "Of the current (or last) read." },
  { key: "lists", label: "Shelves and lists", hint: "Takes effect once shelves exist." },
];

const STATUS: Record<string, string> = { want: "Want to read", reading: "Reading", read: "Read", dnf: "DNF", unread: "Want to read" };

function fmt(field: string, v: string, side: "library" | "hardcover"): string {
  if (v === "") return field === "status" && side === "hardcover" ? "not on a shelf" : "none";
  if (field === "status") return STATUS[v] ?? v;
  if (field === "progress") return `${v} %`;
  if (field === "rating") return `${v} ★`;
  return v;
}

const FIELD_LABEL: Record<string, string> = {
  status: "Status", progress: "Progress", rating: "Rating", started: "Started", finished: "Finished", review: "Review", list: "List",
};

export function HardcoverSyncPage() {
  const { data: conn } = useHardcoverConnection();
  const { data: status, isPending, isError, error, refetch, isFetching } = useSyncStatus();
  const save = useSaveSyncSettings();
  const run = useRunSync();
  const refresh = useRefreshHardcover();
  // One fetch or sync at a time: the server returns the one already going,
  // and the buttons say so while it runs.
  const { data: tasks } = useJobTasks();
  const fetching = !!tasks?.some((t) => t.kind === "hardcover.refresh" && t.active);
  const syncing = !!tasks?.some((t) => t.kind === "hardcover.sync" && t.active);
  const s = useShownRules(status?.settings);
  const set = (patch: Partial<SyncSettings>) => s && save.mutate({ ...s, ...patch });

  if (isError && !status) {
    return (
      <div className="sync-page">
        <h1>Hardcover sync</h1>
        <p className="error">Could not load the sync settings: {error.message}</p>
        <button className="btn" disabled={isFetching} onClick={() => refetch()}>Try again</button>
      </div>
    );
  }
  if (isPending || !s || !status) return <div className="sync-page"><p className="muted">Loading…</p></div>;

  return (
    <div className="sync-page">
      <div className="toolbar">
        <h1>Hardcover sync</h1>
        <button className="btn btn-quiet" disabled={!conn?.configured || refresh.isPending || fetching} onClick={() => refresh.mutate()}>
          {fetching ? "Fetching…" : "Fetch from Hardcover"}
        </button>
        <button className="btn" disabled={!s.enabled || !conn?.configured || run.isPending || syncing} onClick={() => run.start()}>
          {syncing ? "Syncing…" : "Sync now"}
        </button>
      </div>
      {[save.error, run.error, refresh.error].map((e, i) => e && <p className="error" key={i}>{e.message}</p>)}

      <HardcoverAccount />

      <div className="sync-grid">
        <section className="panel">
          <div className="panel-head" id="setting-hardcoverSync.enabled">
            <div>
              <h2>Two-way sync</h2>
              <p className="muted small">
                {s.enabled
                  ? "On. Changes here and on Hardcover meet in the middle by the rules below."
                  : "Off. Nothing is sent or taken over. The preview shows what would happen."}
              </p>
            </div>
            <Switch on={s.enabled} onChange={(v) => set({ enabled: v })} label="Two-way sync" />
          </div>
          <div className="stats">
            <Stat n={status.linked} label="linked books" />
            <Stat n={status.queued} label="waiting" />
            <Stat n={status.retrying} label="retrying" tone={status.retrying ? "warn" : undefined} />
            <Stat n={status.conflicts} label="conflicts" tone={status.conflicts ? "warn" : undefined} />
            {status.requestsLeft !== undefined && <Stat n={status.requestsLeft} label="requests left today" />}
          </div>
          {status.lastError && <p className="error small">Last error: {status.lastError}</p>}

          <h3 className="sub">What goes where</h3>
          <div className="rules">
            {FIELDS.map((f) => (
              <div className="rule" key={f.key} id={`setting-hardcoverSync.${f.key}`}>
                <div>
                  <div className="rule-label">{f.label}</div>
                  <div className="muted small">{f.hint}</div>
                </div>
                <Segmented
                  value={s[f.key]}
                  options={f.key === "progress" ? DIRS.filter((d) => d.value === "toHardcover" || d.value === "off") : DIRS}
                  onChange={(v) => set({ [f.key]: v })}
                />
              </div>
            ))}
          </div>

          <h3 className="sub">Rules</h3>
          <div className="rules">
            <div className="rule" id="setting-hardcoverSync.statusFromHardcover">
              <div>
                <div className="rule-label">Statuses taken from Hardcover</div>
                <div className="muted small">Only applies when status comes from Hardcover.</div>
              </div>
              <Segmented value={s.statusFromHardcover} disabled={s.status === "off" || s.status === "toHardcover"}
                options={[{ value: "all", label: "Every status" }, { value: "readOnly", label: "Only “Read”" }]}
                onChange={(v) => set({ statusFromHardcover: v })} />
            </div>
            <div className="rule" id="setting-hardcoverSync.conflicts">
              <div>
                <div className="rule-label">When both sides changed</div>
                <div className="muted small">The same field, since the last sync. “Ask me” puts it in the review queue.</div>
              </div>
              <Segmented value={s.conflicts}
                options={[
                  { value: "newest", label: "Newest wins" },
                  { value: "hardcover", label: "Hardcover wins" },
                  { value: "library", label: "Library wins" },
                  { value: "ask", label: "Ask me" },
                ]}
                onChange={(v) => set({ conflicts: v })} />
            </div>
            <div className="rule" id="setting-hardcoverSync.push">
              <div>
                <div className="rule-label">Send changes to Hardcover</div>
                <div className="muted small">Hardcover's own changes come in with the fetch every 30 minutes.</div>
              </div>
              <div className="rule-ctl">
                <Segmented value={s.push}
                  options={[
                    { value: "instant", label: "Right away" },
                    { value: "batched", label: `Every ${s.batchMinutes} min` },
                    { value: "manual", label: "Only on Sync now" },
                  ]}
                  onChange={(v) => set({ push: v })} />
                {s.push === "batched" && (
                  <input className="num" type="number" min={5} max={1440} defaultValue={s.batchMinutes}
                    onBlur={(e) => {
                      const n = Math.round(Number(e.target.value));
                      if (n >= 5 && n <= 1440 && n !== s.batchMinutes) set({ batchMinutes: n });
                    }} />
                )}
              </div>
            </div>
            <div className="rule" id="setting-hardcoverSync.addToHardcover">
              <div>
                <div className="rule-label">Add library books to Hardcover</div>
                <div className="muted small">Linked books on no Hardcover shelf go there as Want to read (or their status here). Taking one off Hardcover is respected.</div>
              </div>
              <Switch on={s.addToHardcover} onChange={(v) => set({ addToHardcover: v })} label="Add library books to Hardcover" />
            </div>
            <div className="rule" id="setting-hardcoverSync.hardcoverOnly">
              <div>
                <div className="rule-label">Books only on Hardcover</div>
                <div className="muted small">On your Hardcover shelves, not in the library.</div>
              </div>
              <Segmented value={s.hardcoverOnly} options={[{ value: "list", label: "List them" }, { value: "ignore", label: "Ignore" }]}
                onChange={(v) => set({ hardcoverOnly: v })} />
            </div>
            <div className="rule" id="setting-hardcoverSync.libraryOnly">
              <div>
                <div className="rule-label">Books not on Hardcover</div>
                <div className="muted small">In the library, not linked to a Hardcover book.</div>
              </div>
              <Segmented value={s.libraryOnly} options={[{ value: "list", label: "List them" }, { value: "ignore", label: "Ignore" }]}
                onChange={(v) => set({ libraryOnly: v })} />
            </div>
          </div>
        </section>

        <div className="sync-side">
          <Conflicts />
          <Preview settings={s} />
          <Log />
          <OneSided hcCount={status.hardcoverOnly} libCount={status.libraryOnly} settings={s} />
        </div>
      </div>
    </div>
  );
}

function Stat({ n, label, tone }: { n: number; label: string; tone?: "warn" }) {
  return (
    <div className={"stat" + (tone ? " stat-" + tone : "")}>
      <div className="stat-n">{n.toLocaleString()}</div>
      <div className="stat-l">{label}</div>
    </div>
  );
}

function Arrow({ dir }: { dir: string }) {
  if (dir === "toHardcover") return <span className="dir dir-to" title="To Hardcover">→ HC</span>;
  if (dir === "fromHardcover") return <span className="dir dir-from" title="From Hardcover">← HC</span>;
  return <span className="dir">⇄</span>;
}

function ChangeRows({ items, max = 300, showTime }: { items: (SyncChange & { at?: string })[]; max?: number; showTime?: boolean }) {
  const shown = items.slice(0, max);
  return (
    <>
      <table className="changes changes-rows">
        <tbody>
          {shown.map((c, i) => (
            <tr key={i} className={"out-" + c.outcome}>
              {showTime && <td className="muted nowrap">{c.at ? new Date(c.at).toLocaleString([], { dateStyle: "short", timeStyle: "short" }) : ""}</td>}
              <td className="title">{c.bookId ? <Link to={`/books/${c.bookId}`}>{c.title}</Link> : c.title}</td>
              <td className="nowrap">{FIELD_LABEL[c.field] ?? c.field}</td>
              <td className="nowrap"><Arrow dir={c.direction} /></td>
              <td className="vals">
                {c.direction === "none"
                  ? <>here {fmt(c.field, c.to, "library")}, Hardcover {fmt(c.field, c.from, "hardcover")}</>
                  : <>{fmt(c.field, c.from, c.direction === "toHardcover" ? "hardcover" : "library")} → <b>{fmt(c.field, c.to, c.direction === "toHardcover" ? "library" : "hardcover")}</b></>}
              </td>
              <td className="muted small">{c.outcome === "planned" || c.outcome === "done" ? "" : c.outcome}{c.message ? ` · ${c.message}` : ""}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {items.length > max && <p className="muted small">and {items.length - max} more</p>}
    </>
  );
}

function Preview({ settings }: { settings: SyncSettings }) {
  // Preview under the rules as shown, sync switched on (to see what it would do).
  const rules = useMemo(() => ({ ...settings, enabled: true }), [settings]);
  const { data, isFetching, isPending, isError, error, refetch, outdated } = useSyncPreview(rules);
  const items = data?.items ?? [];
  const count = (pred: (c: SyncChange) => boolean) => items.filter(pred).length;
  const to = count((c) => c.outcome === "planned" && c.direction === "toHardcover");
  const from = count((c) => c.outcome === "planned" && c.direction === "fromHardcover");
  const conflicts = count((c) => c.outcome === "conflict");
  const skipped = count((c) => c.outcome === "skipped");
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Preview</h2>
          <p className="muted small">What a sync would do now under these rules, from the cached Hardcover data. Nothing is changed.</p>
        </div>
        {(isFetching || outdated) && <span className="muted small">Comparing…</span>}
      </div>
      {!isError && !isPending && (
        // The answer for the rules before the last change: shown faded
        // until the new one is in, never as the current state.
        <div className={"stats" + (outdated ? " outdated" : "")}>
          <Stat n={to} label="to Hardcover" />
          <Stat n={from} label="from Hardcover" />
          <Stat n={conflicts} label="conflicts" tone={conflicts ? "warn" : undefined} />
          <Stat n={skipped} label="skipped" />
        </div>
      )}
      {isError ? (
        // An answer that did not come is no agreement (BS-47).
        <div>
          <p className="error">Could not compare: {error.message}</p>
          <button className="btn" disabled={isFetching} onClick={() => refetch()}>Try again</button>
        </div>
      ) : isPending || (outdated && items.length === 0) ? (
        <p className="muted">Comparing your library with Hardcover…</p>
      ) : items.length === 0 ? (
        <p className="muted">Library and Hardcover agree.</p>
      ) : (
        <div className={outdated ? "outdated" : undefined}>
          <ChangeRows items={items} max={200} />
        </div>
      )}
    </section>
  );
}

function Conflicts() {
  const { data } = useSyncConflicts();
  const { data: queue } = useReviewQueue("hardcover.conflict");
  const resolve = useResolveReview();
  const items = data?.items ?? [];
  if (items.length === 0) return null;
  const byBook = new Map<number, typeof items>();
  items.forEach((c) => byBook.set(c.bookId, [...(byBook.get(c.bookId) ?? []), c]));
  return (
    <section className="panel panel-warn">
      <h2>Waiting for you</h2>
      <p className="muted small">Changed on both sides since the last sync.</p>
      {[...byBook.entries()].map(([bookId, cs]) => {
        const item = queue?.items.find((i) => i.book.id === bookId);
        return (
          <div className="conflict" key={bookId}>
            <div className="conflict-title"><Link to={`/books/${bookId}`}>{cs[0].title}</Link></div>
            {cs.map((c) => (
              <div className="small" key={c.field}>
                {FIELD_LABEL[c.field]}: here <b>{fmt(c.field, c.libraryValue, "library")}</b>, Hardcover <b>{fmt(c.field, c.hardcoverValue, "hardcover")}</b>
              </div>
            ))}
            {item && wasStale(resolve, item.id) && <StaleNote />}
            <div className="conflict-actions">
              <button className="btn btn-small" disabled={!item} onClick={() => item && resolve.mutate({ id: item.id, title: cs[0].title, action: "keepLibrary", seen: seenValues(cs) })}>Keep library</button>
              <button className="btn btn-small btn-quiet" disabled={!item} onClick={() => item && resolve.mutate({ id: item.id, title: cs[0].title, action: "keepHardcover", seen: seenValues(cs) })}>Keep Hardcover</button>
            </div>
          </div>
        );
      })}
    </section>
  );
}

function Log() {
  const { data } = useSyncLog();
  const [open, setOpen] = useState(false);
  const items = (data?.items ?? []).map((e) => ({ ...e.change, at: e.at }));
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>What happened</h2>
          <p className="muted small">Everything the sync sent, took over, skipped or could not do.</p>
        </div>
        {items.length > 8 && <button className="link-btn" onClick={() => setOpen(!open)}>{open ? "Show less" : `Show all ${items.length}`}</button>}
      </div>
      {items.length === 0 ? <p className="muted">Nothing yet.</p> : <ChangeRows items={items} max={open ? 200 : 8} showTime />}
    </section>
  );
}

function OneSided({ hcCount, libCount, settings }: { hcCount: number; libCount: number; settings: SyncSettings }) {
  const [open, setOpen] = useState(false);
  const { data } = useOneSided();
  if (settings.hardcoverOnly === "ignore" && settings.libraryOnly === "ignore") return null;
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>On one side only</h2>
          <p className="muted small">
            {settings.hardcoverOnly === "list" && <>{hcCount} on Hardcover only</>}
            {settings.hardcoverOnly === "list" && settings.libraryOnly === "list" && " · "}
            {settings.libraryOnly === "list" && <>{libCount} in the library only</>}
          </p>
        </div>
        <button className="link-btn" onClick={() => setOpen(!open)}>{open ? "Hide" : "Show"}</button>
      </div>
      {open && data && (
        <div className="one-sided">
          {settings.hardcoverOnly === "list" && (
            <div>
              <h3 className="sub">Only on Hardcover</h3>
              <ul>{data.hardcoverOnly.map((b) => <li key={b.hardcoverBookId}><b>{b.title}</b> <span className="muted">{b.authors} · {STATUS[b.status] ?? b.status}</span></li>)}</ul>
            </div>
          )}
          {settings.libraryOnly === "list" && (
            <div>
              <h3 className="sub">Only in the library</h3>
              <ul>{data.libraryOnly.map((b) => <li key={b.bookId}><Link to={`/books/${b.bookId}`}><b>{b.title}</b></Link> <span className="muted">{b.authors} · {b.match === "review" ? "match waiting for review" : b.match === "pending" ? "not matched yet" : "not found"}</span></li>)}</ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
