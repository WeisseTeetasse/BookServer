// /settings/*: one place for everything that is set up once and then left
// alone (the Kobo, the Hardcover sync). A list of sections on the left, the
// section's page on the right. Full width.
import { NavLink, Outlet } from "react-router";
import { Icon, type IconName } from "../components/Icon";
import "./settings.css";

const SECTIONS: { to: string; label: string; hint: string; icon: IconName }[] = [
  { to: "/settings/kobo", label: "Kobo", hint: "Devices, sync, KEPUB", icon: "ereader" },
  { to: "/settings/hardcover", label: "Hardcover sync", hint: "Rules, preview, conflicts", icon: "shuffle" },
];

export function SettingsLayout() {
  return (
    <div className="settings">
      <nav className="settings-nav" aria-label="Settings">
        <h1>Settings</h1>
        {SECTIONS.map((s) => (
          <NavLink key={s.to} to={s.to}>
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
