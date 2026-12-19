import { useDeferredValue, useState } from "react";
import { useLibraryCounts, type BookSort, type ReadingStatus } from "../../api/library";
import { Icon } from "../../components/Icon";
import { CoverGrid } from "../../library/CoverGrid";
import { Empty, STATUS } from "../../library/parts";
import { useShuffleSeed } from "../../library/shuffle";
import { defineWidget, type WidgetProps } from "../types";
import { MoreLink, WidgetHeader } from "../shared";
import "../../library/library.css";
import "./librarywidget.css";

// The whole library at the bottom of home: scroll down past the widgets and
// the cover grid simply goes on (the same virtualized grid as /library, so
// any size of library stays smooth). The board keeps it last and full width.

type Opts = { sort: BookSort; status: string };

const SORTS: { value: BookSort; label: string; order?: "asc" | "desc" }[] = [
  { value: "random", label: "Random" },
  { value: "added", label: "Recently added", order: "desc" },
  { value: "title", label: "Title", order: "asc" },
  { value: "author", label: "Author", order: "asc" },
  { value: "series", label: "Series", order: "asc" },
  { value: "published", label: "Year published", order: "desc" },
];

function LibraryWidget({ opts, setOpts, arranging }: WidgetProps<Opts>) {
  const [text, setText] = useState("");
  const q = useDeferredValue(text.trim());
  const sort = SORTS.find((s) => s.value === opts.sort) ?? SORTS[0];
  const status = (STATUS.some((s) => s.key === opts.status) ? opts.status : undefined) as ReadingStatus | undefined;
  const counts = useLibraryCounts({ q: q || undefined });
  const total = status ? counts.data?.status[status] : counts.data?.total;
  const tab = arranging ? -1 : 0;
  const seed = useShuffleSeed();

  return (
    <>
      <WidgetHeader icon="books" title="Library">
        {total != null && <span className="lw-n">{total.toLocaleString()} books</span>}
        <MoreLink to="/library">Open</MoreLink>
      </WidgetHeader>
      <div className="lw-bar">
        <label className="lw-search">
          <Icon name="search" size={16} />
          <input
            type="search"
            placeholder="Find in your library"
            value={text}
            tabIndex={tab}
            onChange={(e) => setText(e.target.value)}
          />
        </label>
        <div className="lw-chips" role="group" aria-label="Reading status">
          <button type="button" tabIndex={tab} className={!status ? "on" : ""} onClick={() => setOpts({ status: "" })}>
            All
          </button>
          {STATUS.map((s) => (
            <button key={s.key} type="button" tabIndex={tab} className={status === s.key ? "on" : ""} onClick={() => setOpts({ status: s.key })}>
              {s.label}
            </button>
          ))}
        </div>
        <select tabIndex={tab} value={sort.value} onChange={(e) => setOpts({ sort: e.target.value as BookSort })} aria-label="Sort">
          {SORTS.map((s) => (
            <option key={s.value} value={s.value}>
              {s.label}
            </option>
          ))}
        </select>
      </div>
      <div className="lib lw-grid">
        <CoverGrid
          kind="home-library"
          filter={{ q: q || undefined, status, sort: sort.value, ...(sort.value === "random" ? { seed } : { order: sort.order }) }}
          empty={
            <Empty icon={q ? "search" : "book"} title={q ? `Nothing matches “${q}”` : "No books here yet"}>
              {q ? "Try fewer words, or another status." : "Drop EPUB files anywhere on the page to add them."}
            </Empty>
          }
        />
      </div>
    </>
  );
}

export default defineWidget<Opts>({
  type: "library",
  name: "Library",
  desc: "Your whole library at the bottom of home, as you scroll",
  icon: "books",
  size: { w: 12, h: 4, minH: 3 },
  place: "bottom",
  defaults: { sort: "random", status: "" },
  Component: LibraryWidget,
});
