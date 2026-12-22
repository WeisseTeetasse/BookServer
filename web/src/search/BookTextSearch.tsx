// Search inside one book (book page). Starts with ?find=… when coming from
// the global search's results inside books. A passage opens the reader there.
import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { useBookTextSearch } from "../api/search";
import { Icon } from "../components/Icon";
import { passageHref } from "./passage";
import { PassageLink } from "./PassageLink";
import { Snippet } from "./Snippet";
import "./search.css";

export function BookTextSearch({ bookId }: { bookId: number }) {
  const [sp, setSp] = useSearchParams();
  const find = sp.get("find") ?? "";
  const [q, setQ] = useState(find);
  const [dq, setDq] = useState(find);
  const box = useRef<HTMLElement>(null);
  useEffect(() => {
    const t = window.setTimeout(() => setDq(q), 200);
    return () => window.clearTimeout(t);
  }, [q]);
  useEffect(() => {
    setQ(find);
    setDq(find);
    if (!find) return;
    // After the page's own scroll to the top.
    const t = window.setTimeout(() => box.current?.scrollIntoView({ block: "start", behavior: "smooth" }), 250);
    return () => window.clearTimeout(t);
  }, [bookId, find]);
  const { data, isFetching } = useBookTextSearch(bookId, dq);
  const shown = dq.trim() ? data : undefined;
  return (
    <section className="bts" ref={box}>
      <label className="bts-field">
        <Icon name="search" size={16} stroke={2.2} />
        <input
          type="search"
          value={q}
          placeholder="Search inside this book"
          aria-label="Search inside this book"
          spellCheck={false}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") setQ("");
            if (e.key === "Enter")
              setSp((p) => {
                const n = new URLSearchParams(p);
                if (q.trim()) n.set("find", q.trim());
                else n.delete("find");
                return n;
              }, { replace: true });
          }}
        />
        {isFetching && <span className="sr-spin" />}
      </label>
      {shown && (
        <>
          <p className="bts-meta">
            {!shown.indexed
              ? "The text of this book is not searchable yet (it is still being read, or the file could not be read)."
              : shown.matches === 0
                ? `Nothing found for “${shown.query}”.`
                : `${shown.matches} ${shown.matches === 1 ? "match" : "matches"}${shown.items.length < shown.matches ? `, the first ${shown.items.length} shown` : ""}`}
          </p>
          <ul className="bts-list">
            {shown.items.map((s, i) => (
              <li key={i}>
                <PassageLink className="bts-open" href={passageHref(bookId, shown.query, s)}>
                  <Snippet s={s} chapter />
                </PassageLink>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}
