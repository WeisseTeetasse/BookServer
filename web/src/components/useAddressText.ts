// The text of a search field that is also kept in the address (?q=…): typing
// goes to the address a moment later, and an address changed from outside
// (Back, a link, "Show everything") goes into the field.
//
// The address follows typing with a delay, so by the time it shows what was
// typed the field may already hold more. Such an echo of our own writing is
// recognised and left alone; putting it into the field would undo the letters
// typed since.
import { useEffect, useRef, useState } from "react";

/**
 * `value` is the text in the address, `write` puts a (trimmed) text there.
 * Returns the field's text and its setter.
 */
export function useAddressText(value: string, write: (text: string) => void, delay: number) {
  const [text, setText] = useState(value);
  const trimmed = text.trim();
  // The newest one: other parts of the address may change while a write waits.
  const save = useRef(write);
  save.current = write;
  const seen = useRef(value); // the address as last shown
  const written = useRef<string[]>([]); // our writes the address does not show yet, oldest first

  useEffect(() => {
    if (value === seen.current) return;
    seen.current = value;
    const own = written.current.indexOf(value);
    if (own >= 0) {
      written.current.splice(0, own + 1);
      return;
    }
    written.current = [];
    setText(value);
  }, [value]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      if (trimmed === (written.current.at(-1) ?? seen.current)) return;
      written.current.push(trimmed);
      save.current(trimmed);
    }, delay);
    return () => window.clearTimeout(t);
  }, [trimmed, delay]);

  return [text, setText] as const;
}
