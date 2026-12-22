// A passage that opens the web reader there, in a window of its own: an
// ordinary link, so Safari does not block it. Without a place (no KEPUB) it
// is the passage alone.
import type { ReactNode } from "react";
import { Link } from "react-router";

export function PassageLink({ href, className, children }: { href: string | null; className: string; children: ReactNode }) {
  if (!href) return <>{children}</>;
  return (
    // The row around it has a click of its own.
    <Link className={className} to={href} target="_blank" rel="noopener" onClick={(e) => e.stopPropagation()}>
      {children}
    </Link>
  );
}
