// /authors/:id and /series/:id: one author's or one series' books.
import { Link, useNavigate, useParams } from "react-router";
import { missing } from "../api/queryClient";
import { useAuthor, useLibraryCounts, useSeries } from "../api/library";
import { CoverGrid } from "./CoverGrid";
import { Icon } from "./icons";
import { CoverFan, Missing } from "./parts";
import { SeriesMeter, Toolbar, useBookFilterParams } from "./LibraryPage";
import { SeriesPath } from "./SeriesPath";
import { SaveSmartShelfButton } from "./ShelvesPage";
import "./library.css";

function Back() {
  const nav = useNavigate();
  return (
    <button type="button" className="back" onClick={() => (history.length > 1 ? nav(-1) : nav("/library"))}>
      <Icon name="left" size={15} stroke={2.3} />
      Back
    </button>
  );
}

export function AuthorPage() {
  const id = Number(useParams().authorId);
  const author = useAuthor(id);
  const f = useBookFilterParams({ sort: "series" });
  const counts = useLibraryCounts({ authorId: id });
  const a = author.data;
  if (missing(author)) {
    return (
      <div className="lib">
        <Back />
        <Missing q={author} what="This author" icon="user" title="This author is not in the library">
          <Link className="lnk" to="/library/authors">
            All authors
          </Link>
        </Missing>
      </div>
    );
  }
  return (
    <div className="lib">
      <header className="grp-head">
        <CoverFan covers={a?.covers ?? []} size="lg" />
        <div>
          <Back />
          <div className="kick">Author</div>
          <h1>{a?.name ?? " "}</h1>
          {a && (
            <p className="by">
              {a.bookCount} {a.bookCount === 1 ? "book" : "books"} in your library
              {a.readCount > 0 && `, ${a.readCount} read`}
            </p>
          )}
        </div>
      </header>
      <Toolbar
        f={f}
        total={counts.data?.total}
        byStatus={counts.data?.status}
        extra={<SaveSmartShelfButton filter={{ authorId: id, status: f.status }} sort={f.sort} order={f.order} />}
      />
      {f.sort === "series" ? (
        <SeriesPath filter={{ authorId: id, sort: f.sort, order: f.order, status: f.status }} />
      ) : (
        <CoverGrid filter={{ authorId: id, sort: f.sort, order: f.order, status: f.status }} />
      )}
    </div>
  );
}

const SERIES_SORTS = [
  { value: "series" as const, label: "Series order", order: "asc" as const },
  { value: "published" as const, label: "Year published", order: "asc" as const },
  { value: "added" as const, label: "Recently added", order: "desc" as const },
  { value: "title" as const, label: "Title", order: "asc" as const },
];

export function SeriesPage() {
  const id = Number(useParams().seriesId);
  const series = useSeries(id);
  const f = useBookFilterParams({ sort: "series" }, SERIES_SORTS);
  const counts = useLibraryCounts({ seriesId: id });
  const s = series.data;
  if (missing(series)) {
    return (
      <div className="lib">
        <Back />
        <Missing q={series} what="This series" icon="stack" title="This series is not in the library">
          <Link className="lnk" to="/library/series">
            All series
          </Link>
        </Missing>
      </div>
    );
  }
  return (
    <div className="lib">
      <header className="grp-head">
        <CoverFan covers={s?.covers ?? []} size="lg" />
        <div>
          <Back />
          <div className="kick">Series</div>
          <h1>{s?.name ?? " "}</h1>
          {s && (
            <p className="by">
              {s.authors.map((a, i) => (
                <span key={a.id}>
                  {i > 0 && ", "}
                  <Link to={`/authors/${a.id}`}>{a.name}</Link>
                </span>
              ))}
            </p>
          )}
          {s && <SeriesMeter read={s.readCount} total={s.bookCount} />}
        </div>
      </header>
      <Toolbar
        f={f}
        total={counts.data?.total}
        byStatus={counts.data?.status}
        sorts={SERIES_SORTS}
        extra={<SaveSmartShelfButton filter={{ seriesId: id, status: f.status }} sort={f.sort} order={f.order} />}
      />
      <CoverGrid filter={{ seriesId: id, sort: f.sort, order: f.order, status: f.status }} />
    </div>
  );
}
