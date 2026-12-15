import { useDeferredValue, useState } from "react";
import { absoluteUrl } from "../api/client";
import { useBooks } from "../api/hooks";

export function LibraryPage() {
  const [q, setQ] = useState("");
  const query = useDeferredValue(q.trim());
  const { data, isPending, isError, error } = useBooks({ q: query || undefined, limit: 500 });

  return (
    <div className="library">
      <div className="toolbar">
        <h1>Library</h1>
        <input
          className="search"
          type="search"
          placeholder="Search titles, authors, series"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        <span className="muted small">{data ? `${data.total} books` : ""}</span>
      </div>
      {isError && <p className="error">{String(error)}</p>}
      {!isPending && data?.total === 0 && (
        <div className="empty">
          <p>{query ? "Nothing matches that search." : "No books yet."}</p>
          {!query && <p className="muted small">Upload and import arrive in the next phase.</p>}
        </div>
      )}
      <div className="grid">
        {data?.items.map((b) => (
          <figure key={b.id} className="tile">
            <div className="cover" style={{ background: b.coverColor ?? undefined }}>
              {b.coverUrl ? <img src={absoluteUrl(b.coverUrl)} alt="" loading="lazy" /> : <span>{b.title}</span>}
            </div>
            <figcaption>
              <div className="tile-title">{b.title}</div>
              <div className="muted small">{b.authors.map((a) => a.name).join(", ")}</div>
            </figcaption>
          </figure>
        ))}
      </div>
    </div>
  );
}
