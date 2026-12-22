// The text of a search field that is also kept in the address (?q=…): typing
// goes to the address a moment later, and an address changed from outside
// (Back, a link, "Show everything") goes into the field.
//
// The address follows typing with a delay, so by the time it shows what was
// typed the field may already hold more. Such an echo of our own writing is
// recognised and left alone; putting it into the field would undo the letters
// typed since. So that no other change is taken for an echo, however alike the
// text, each write carries a number in the history entry's state.
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigationType } from "react-router";

let lastWrite = 0;

/**
 * `value` is the text in the address, `write` puts a (trimmed) text there,
 * replacing the history entry and giving it this `state`.
 * Returns the field's text and its setter.
 */
export function useAddressText(value: string, write: (text: string, state: unknown) => void, delay: number) {
  const state = useLocation().state as { typed?: number } | null;
  // Back and Forward bring old entries, with their old numbers.
  const echo = useNavigationType() === "REPLACE" ? state?.typed : undefined;
  return useTypedText(value, echo, (text, typed) => write(text, { ...state, typed }), delay);
}

/** useAddressText without the router: `echo` is the number of the write the address shows, if it shows one. */
export function useTypedText(value: string, echo: number | undefined, write: (text: string, id: number) => void, delay: number) {
  const [text, setText] = useState(value);
  const trimmed = text.trim();
  // The newest one: other parts of the address may change while a write waits.
  const save = useRef(write);
  save.current = write;
  const seen = useRef(value); // the address as last shown
  const written = useRef<{ id: number; text: string }[]>([]); // our writes the address does not show yet, oldest first

  useEffect(() => {
    const changed = value !== seen.current;
    seen.current = value;
    const own = written.current.findIndex((w) => w.id === echo);
    if (own >= 0) {
      written.current.splice(0, own + 1); // the ones before it were skipped
      return;
    }
    if (!changed) return;
    written.current = [];
    setText(value);
  }, [value, echo]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      if (trimmed === (written.current.at(-1)?.text ?? seen.current)) return;
      const id = ++lastWrite;
      written.current.push({ id, text: trimmed });
      save.current(trimmed, id);
    }, delay);
    return () => window.clearTimeout(t);
  }, [trimmed, delay]);

  return [text, setText] as const;
}
