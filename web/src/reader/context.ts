// What the reader window gives its parts (top bar, panels, highlights): the
// open book and the few things they ask of the window.
import { createContext, useContext } from "react";
import type { Engine, Mark, Target } from "./types";

export type Panel = "contents" | "search" | "highlights" | "settings";

export interface Reader {
  bookId: number;
  /** Null until the book is open at its place. */
  engine: Engine | null;
  /** The panel that is open. */
  panel: Panel | null;
  openPanel(p: Panel | null): void;
  /** A jump that leaves the place where it is (contents, search, a highlight): a lookup. */
  lookUp(t: Target): void;
  /** `engine.setMarks` replaces every mark, so each part sets its own kind here. */
  setMarks(layer: "highlights" | "search", marks: Mark[]): void;
}

export const ReaderContext = createContext<Reader | null>(null);

export function useReader(): Reader {
  const reader = useContext(ReaderContext);
  if (!reader) throw new Error("useReader outside the reader window");
  return reader;
}
