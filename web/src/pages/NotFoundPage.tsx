import { Link } from "react-router";

export function NotFoundPage() {
  return (
    <div className="empty">
      <p>This page does not exist.</p>
      <Link to="/">Back home</Link>
    </div>
  );
}
