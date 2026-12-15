// A Hardcover sync conflict (rule "ask") on the review page: the field
// changed here and on Hardcover since the last sync; keep one side.
import { Link } from "react-router";
import { useSyncConflicts } from "../api/hcsync";
import type { ReviewItem } from "../api/review";

const FIELD: Record<string, string> = { status: "Status", progress: "Progress", rating: "Rating", started: "Started", finished: "Finished" };
const STATUS: Record<string, string> = { want: "Want to read", reading: "Reading", read: "Read", dnf: "DNF" };
const show = (field: string, v: string) =>
  v === "" ? "none" : field === "status" ? STATUS[v] ?? v : field === "progress" ? `${v} %` : field === "rating" ? `${v} ★` : v;

export const KIND_CONFLICT = "hardcover.conflict";

export function ConflictReview({ item, decide, skip }: { item: ReviewItem; decide: (action: string) => void; skip?: () => void }) {
  const { data } = useSyncConflicts();
  const fields = (data?.items ?? []).filter((c) => c.bookId === item.book.id);
  return (
    <div className="conflict-review">
      <h2><Link to={`/books/${item.book.id}`}>{item.book.title}</Link></h2>
      <p className="muted">Changed here and on Hardcover since the last sync. Which side should both have?</p>
      <table className="changes">
        <tbody>
          <tr><td /><td className="muted small">Here</td><td className="muted small">Hardcover</td></tr>
          {fields.map((c) => (
            <tr key={c.field}>
              <td className="nowrap"><b>{FIELD[c.field] ?? c.field}</b></td>
              <td>{show(c.field, c.libraryValue)}</td>
              <td>{show(c.field, c.hardcoverValue)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="conflict-actions">
        <button className="btn" onClick={() => decide("keepLibrary")}>Keep library</button>
        <button className="btn btn-quiet" onClick={() => decide("keepHardcover")}>Keep Hardcover</button>
        {skip && <button className="link-btn" onClick={skip}>Skip</button>}
      </div>
      <p className="muted small"><Link to="/settings/hardcover">Sync rules</Link></p>
    </div>
  );
}
