import type { TextSnippet } from "../api/search";

/** A passage with the matching words marked. */
export function Snippet({ s, className, chapter }: { s: TextSnippet; className?: string; chapter?: boolean }) {
  return (
    <span className={className}>
      {chapter && s.chapter && <span className="snip-ch">{s.chapter}</span>}
      {s.parts.map((p, i) => (p.hit ? <mark key={i}>{p.text}</mark> : <span key={i}>{p.text}</span>))}
    </span>
  );
}
