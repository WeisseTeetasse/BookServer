// The Kobo page's activity: when each Kobo last checked in, the books most
// recently sent to it and the latest Kobo lines of the log. Read only; it
// refreshes on `kobo` events (after every sync) and `log` events.
import { Link } from "react-router";
import { useKobo, useKoboActivity } from "../api/kobo";
import { Cover } from "../library/parts";
import { ago } from "./time";
import "../library/library.css";

export function KoboActivity() {
  const { data: status } = useKobo();
  const { data, isPending, isError } = useKoboActivity();
  const devices = status?.devices ?? [];
  if (devices.length === 0 && !data?.recentBooks.length && !data?.log.length) return null;

  return (
    <section className="card kobo-activity lib" aria-label="Recent Kobo activity">
      <div className="kobo-act-head">
        <h2>Recent activity</h2>
        <div className="kobo-checkins">
          {devices.map((d) => (
            <span key={d.id} className="kobo-checkin" title={d.lastSyncAt ? new Date(d.lastSyncAt).toLocaleString() : undefined}>
              <i className={d.lastSyncAt && Date.now() - new Date(d.lastSyncAt).getTime() < 86_400_000 ? "on" : ""} />
              <b>{d.name}</b>
              <span className="muted">{d.lastSyncAt ? `checked in ${ago(d.lastSyncAt)}` : "never checked in"}</span>
            </span>
          ))}
        </div>
      </div>
      {isError && <p className="error small">Could not load the Kobo activity.</p>}

      <div className="sub">Recently sent to the Kobo</div>
      {isPending ? (
        <div className="kobo-sent kobo-sent-loading" />
      ) : data && data.recentBooks.length > 0 ? (
        <div className="kobo-sent">
          {data.recentBooks.map((b) => {
            const body = (
              <>
                <Cover url={b.coverUrl} color={b.coverColor} title={b.title} />
                <b>{b.title}</b>
                <small>
                  {ago(b.syncedAt)}
                  {devices.length > 1 && ` · ${b.deviceName}`}
                  {b.removedOnKobo && " · removed on the Kobo"}
                  {b.waiting && " · waiting for the Kobo to confirm"}
                </small>
              </>
            );
            return b.bookId ? (
              <Link key={`${b.deviceId}-${b.bookId}`} to={`/books/${b.bookId}`} className="kobo-sent-book" title={b.authors}>
                {body}
              </Link>
            ) : (
              <span key={`${b.deviceId}-${b.title}-${b.syncedAt}`} className="kobo-sent-book gone">
                {body}
              </span>
            );
          })}
        </div>
      ) : (
        <p className="muted small">Nothing sent yet. Books arrive on the Kobo with its next sync.</p>
      )}

      <div className="sub kobo-log-head">
        Kobo log
        <Link to="/settings/activity?area=kobo" className="lnk">
          Open in the log
        </Link>
      </div>
      {data && data.log.length > 0 ? (
        <ol className="kobo-log">
          {data.log.map((e) => (
            <li key={e.id} className={`lvl-${e.level}`}>
              <time dateTime={e.at} title={new Date(e.at).toLocaleString()}>
                {clock(e.at)}
              </time>
              <span>{e.message}</span>
            </li>
          ))}
        </ol>
      ) : (
        !isPending && <p className="muted small">No Kobo events yet.</p>
      )}
    </section>
  );
}

/** "14:05" today, "Mon 14:05" this week, else the date. */
function clock(iso: string): string {
  const d = new Date(iso);
  const t = d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  const days = (Date.now() - d.getTime()) / 86_400_000;
  if (d.toDateString() === new Date().toDateString()) return t;
  if (days < 6) return `${d.toLocaleDateString(undefined, { weekday: "short" })} ${t}`;
  return d.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}
