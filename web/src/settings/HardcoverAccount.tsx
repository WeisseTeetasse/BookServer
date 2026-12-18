// Settings > Hardcover sync: the account panel. Paste a token, the server
// checks it in a background job, and the panel shows the account it belongs
// to (or that Hardcover refused it). The token itself never comes back from
// the server, only its last four characters.
import { useState, type FormEvent } from "react";
import { useHardcoverConnection, useRemoveHardcoverToken, useSetHardcoverToken } from "../api/hcsync";

export function HardcoverAccount() {
  const { data: conn, isError, refetch } = useHardcoverConnection();
  const set = useSetHardcoverToken();
  const remove = useRemoveHardcoverToken();
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);
  // While the check runs: the refresh/error times from before the save.
  const [checking, setChecking] = useState<{ refresh?: string; error?: string } | null>(null);
  const [confirmRemove, setConfirmRemove] = useState(false);

  if (isError && !conn) {
    return (
      <section className="panel hc-account" aria-label="Hardcover account">
        <p className="error">Could not load the Hardcover connection.</p>
        <button className="btn" onClick={() => refetch()}>Try again</button>
      </section>
    );
  }
  if (!conn) return null;

  const done = checking && (conn.tokenRejected || conn.lastRefreshAt !== checking.refresh || conn.lastErrorAt !== checking.error);
  if (done) setChecking(null);
  const isChecking = !!checking && !done;
  const showForm = !conn.configured || conn.tokenRejected || editing;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const t = token.trim();
    if (!t) return;
    const before = { refresh: conn.lastRefreshAt, error: conn.lastErrorAt };
    set.mutate(t, {
      onSuccess: () => {
        setChecking(before);
        setToken("");
        setEditing(false);
      },
    });
  };

  let state;
  if (isChecking) state = <span className="muted">Checking the token with Hardcover…</span>;
  else if (!conn.configured) state = <span className="muted">Not connected. Paste your Hardcover API token to start syncing.</span>;
  else if (conn.tokenRejected) state = <span className="error">Hardcover refused the token (wrong or expired). Paste a new one.</span>;
  else
    state = (
      <span>
        Connected as <b>{conn.user?.username ?? "…"}</b>
        {conn.tokenHint && <span className="muted"> · token ending in {conn.tokenHint}</span>}
      </span>
    );

  return (
    <section className="panel hc-account" aria-label="Hardcover account">
      <div className="panel-head">
        <div>
          <h2>Hardcover account</h2>
          <p className="small" role="status">{state}</p>
          {!isChecking && conn.configured && !conn.tokenRejected && conn.lastError && (
            <p className="error small">Last error: {conn.lastError}</p>
          )}
        </div>
        {conn.configured && !showForm && !isChecking && (
          <div className="hc-account-acts">
            <button className="btn btn-quiet" onClick={() => setEditing(true)}>Change token</button>
            {confirmRemove ? (
              <>
                <button className="btn btn-danger" disabled={remove.isPending} onClick={() => remove.mutate(undefined, { onSettled: () => setConfirmRemove(false) })}>
                  Remove token
                </button>
                <button className="btn btn-quiet" onClick={() => setConfirmRemove(false)}>Keep</button>
              </>
            ) : (
              <button className="btn btn-quiet" onClick={() => setConfirmRemove(true)}>Remove…</button>
            )}
          </div>
        )}
      </div>
      {showForm && !isChecking && (
        <form className="hc-token" onSubmit={submit}>
          <input
            type="password"
            name="hardcover-token"
            autoComplete="off"
            spellCheck={false}
            aria-label="Hardcover API token"
            placeholder="Paste your token"
            value={token}
            onChange={(e) => setToken(e.target.value)}
          />
          <button className="btn" type="submit" disabled={!token.trim() || set.isPending}>
            {set.isPending ? "Saving…" : "Save and check"}
          </button>
          {editing && (
            <button className="btn btn-quiet" type="button" onClick={() => { setEditing(false); setToken(""); }}>
              Cancel
            </button>
          )}
          <p className="muted small hc-token-help">
            Find it on hardcover.app under Settings, API access. It is kept on this server only.
          </p>
        </form>
      )}
      {(set.error || remove.error) && <p className="error small">{String((set.error ?? remove.error)?.message)}</p>}
      {confirmRemove && <p className="muted small">Removing the token stops all Hardcover syncing until you add one again. Your library stays as it is.</p>}
    </section>
  );
}
