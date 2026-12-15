import { NavLink, Outlet } from "react-router";
import { useConnection } from "../state/connection";
import { JobTray } from "./JobTray";

export function Shell() {
  return (
    <div className="shell">
      <header className="topbar">
        <NavLink to="/" className="brand">
          <img src="/favicon.svg" alt="" width={26} height={26} />
          <span>BookServer</span>
        </NavLink>
        <nav className="nav">
          <NavLink to="/" end>Home</NavLink>
          <NavLink to="/library">Library</NavLink>
          <NavLink to="/jobs">Activity</NavLink>
        </nav>
        <LinkBadge />
      </header>
      <main className="page">
        <Outlet />
      </main>
      <JobTray />
    </div>
  );
}

function LinkBadge() {
  const link = useConnection((s) => s.link);
  const label = { connecting: "Connecting", live: "Live", offline: "Reconnecting" }[link];
  return (
    <span className={`link-badge link-${link}`} title="Live updates from the server">
      <span className="dot" /> {label}
    </span>
  );
}
