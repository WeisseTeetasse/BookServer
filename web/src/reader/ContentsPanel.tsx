// The table of contents.
import { useEffect, useRef } from "react";
import { absoluteUrl } from "../api/client";
import { useBook } from "../api/library";
import { useReader } from "./context";
import { Panel } from "./Panel";
import { useView } from "./view";

export function ContentsPanel() {
  const { panel } = useReader();
  return panel === "contents" ? <Contents /> : null;
}

function Contents() {
  const { bookId, lookUp } = useReader();
  const { book, page, current, percent, width } = useView();
  const cover = useBook(bookId).data?.coverUrl;
  const now = useRef<HTMLButtonElement>(null);
  useEffect(() => now.current?.scrollIntoView({ block: "center" }), []);
  const columns = width > 1000 ? 2 : 1;
  const start = new Map(book.chapters.map((c) => [c.file, c.start]));
  return (
    <Panel side="left" title="Contents" lead={cover ? <img className="reader-cover" src={absoluteUrl(cover)} alt="" /> : undefined}>
      <div className="reader-pb">
        {book.contents.map((e, i) => {
          const file = e.file;
          const indent = { paddingLeft: 12 + Math.min(e.depth, 4) * 16 };
          if (file === null) {
            return (
              <div key={i} className="reader-row reader-head" style={indent}>
                <span>{e.title}</span>
              </div>
            );
          }
          const here = i === current;
          const at = Math.round((start.get(file) ?? 0) * 100);
          return (
            <button
              type="button"
              key={i}
              ref={here ? now : undefined}
              className={`reader-row${here ? " reader-now" : i < current ? " reader-read" : ""}`}
              aria-current={here ? "location" : undefined}
              style={indent}
              onClick={() => lookUp({ kind: "href", file, ...(e.id && { id: e.id }) })}
            >
              <span>{e.title}</span>
              <small>
                {here && page
                  ? `page ${(page.page - 1) * columns + 1} of ${page.pages * columns}`
                  : i < current
                    ? "read"
                    : `${at} %`}
              </small>
              {here && percent !== null && (
                <span className="reader-mini">
                  <b style={{ width: `${page ? (page.page / page.pages) * 100 : 0}%` }} />
                </span>
              )}
            </button>
          );
        })}
      </div>
    </Panel>
  );
}
