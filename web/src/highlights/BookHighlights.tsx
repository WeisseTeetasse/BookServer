// The book page's highlights, notes and bookmarks, in reading order.
import { useState } from "react";
import { Link } from "react-router";
import { Icon } from "../components/Icon";
import { useBookHighlights, whereLabel } from "../api/highlights";
import { HighlightCard } from "./HighlightCard";
import "./highlights.css";

const SHOWN = 6;

export function BookHighlights({ bookId }: { bookId: number }) {
  const { data } = useBookHighlights(bookId);
  const [all, setAll] = useState(false);
  if (!data || data.items.length === 0) return null;
  const quotes = data.items.filter((h) => h.kind !== "bookmark");
  const marks = data.items.filter((h) => h.kind === "bookmark");
  const shown = all ? quotes : quotes.slice(0, SHOWN);
  return (
    <section className="bk-hl">
      <h4>
        Your highlights
        <span className="muted">{quotes.length}</span>
        {quotes.length > 0 && (
          <Link className="lnk" to="/highlights">
            All highlights
          </Link>
        )}
      </h4>
      {quotes.length > 0 && (
        <div className="hl-list">
          {shown.map((h) => (
            <HighlightCard key={h.id} h={h} showBook={false} />
          ))}
        </div>
      )}
      {quotes.length > SHOWN && (
        <button type="button" className="lnk bk-hl-more" onClick={() => setAll(!all)}>
          {all ? "Show fewer" : `Show all ${quotes.length}`}
        </button>
      )}
      {marks.length > 0 && (
        <div className="bk-marks">
          <span className="muted small">Bookmarks</span>
          {marks.map((m) => (
            <span key={m.id} className="bk-mark" title={new Date(m.createdAt).toLocaleString()}>
              <Icon name="bookmark" size={13} stroke={2} />
              {whereLabel(m) || "Bookmark"}
            </span>
          ))}
        </div>
      )}
    </section>
  );
}
