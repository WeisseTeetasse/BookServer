// /settings/*: one place for everything that is set up once and then left
// alone (the Kobo, the Hardcover sync), plus the background jobs and the activity log. A list of sections on the left, the
// section's page on the right. Full width.
import { Navigate, NavLink, Outlet, useLocation } from "react-router";
import { Icon, type IconName } from "../components/Icon";
import "./settings.css";

const SECTIONS: { to: string; label: string; hint: string; icon: IconName; also?: string[] }[] = [
  { to: "/settings/kobo", label: "Kobo", hint: "Devices, sync, KEPUB", icon: "ereader" },
  { to: "/settings/hardcover", label: "Hardcover sync", hint: "Rules, preview, conflicts", icon: "shuffle" },
  { to: "/settings/jobs", label: "Jobs", hint: "Background tasks, last and next runs", icon: "bolt" },
  { to: "/settings/activity", label: "Activity", hint: "What the server did", icon: "list" },
  { to: "/settings/server", label: "Server", hint: "Memory, storage, versions", icon: "server" },
];

export function SettingsLayout() {
  const { pathname } = useLocation();
  return (
    <div className="settings">
      <nav className="settings-nav" aria-label="Settings">
        <h1>Settings</h1>
        {SECTIONS.map((s) => (
          <NavLink key={s.to} to={s.to} className={({ isActive }) => (isActive || s.also?.includes(pathname) ? "active" : "")}>
            <Icon name={s.icon} size={18} />
            <span>
              <b>{s.label}</b>
              <small>{s.hint}</small>
            </span>
          </NavLink>
        ))}
      </nav>
      <div className="settings-body">
        <Outlet />
      </div>
    </div>
  );
}

/** Redirects an old address to its new place, keeping the query and the
 * #anchor (e.g. /log?area=kobo -> /settings/activity?area=kobo). */
export function MoveTo({ path }: { path: string }) {
  const { search, hash } = useLocation();
  return <Navigate to={`${path}${search}${hash}`} replace />;
}
