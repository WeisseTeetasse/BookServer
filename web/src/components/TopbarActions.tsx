// Lets a page put its own buttons into the floating top bar (e.g. Arrange on
// the home page, or a search field), without the shell knowing about them.
import { createContext, useContext, type ReactNode } from "react";
import { createPortal } from "react-dom";

export const TopbarSlot = createContext<HTMLElement | null>(null);

export function TopbarActions({ children }: { children: ReactNode }) {
  const slot = useContext(TopbarSlot);
  return slot ? createPortal(children, slot) : null;
}
