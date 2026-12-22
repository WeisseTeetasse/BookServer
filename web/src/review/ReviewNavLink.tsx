// "Review" in the floating top bar, with how many items wait. Hidden when
// nothing waits (and not on the review page itself).
import { NavLink, useLocation } from "react-router";
import { Icon } from "../components/Icon";
import { useReviewCount } from "../api/review";

export function ReviewNavLink() {
  const n = useReviewCount() ?? 0;
  const here = useLocation().pathname === "/review";
  if (n === 0 && !here) return null;
  return (
    <NavLink to="/review" aria-label={n ? `Review ${n}` : "Review"} title={n ? `${n} waiting for your decision` : "Review"}>
      <Icon name="check" size={16} stroke={2.1} />
      <span>Review</span>
      {n > 0 && <b className="nav-count">{n > 999 ? "999+" : n}</b>}
    </NavLink>
  );
}
