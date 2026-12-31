import { useState } from "react";
import { NavLink, Outlet, ScrollRestoration, useLocation } from "react-router";
import { useConnection } from "../state/connection";
import { Landscape } from "../home/Vista";
import { Icon } from "./Icon";
import { Failures } from "./Failures";
import { JobTray } from "./JobTray";
import { UploadDropZone } from "../library/UploadDropZone";
import { ImportProblems } from "../library/ImportProblems";
import { TopbarSlot } from "./TopbarActions";
import { ReviewNavLink } from "../review/ReviewNavLink";
import { SearchBox } from "../search/SearchBox";
import { useSettingFocus } from "../search/focus";
import { useAhead } from "../stats/ahead";

/** The browser tab's icon: a test server links another one in index.html. */
const tabIcon = () => document.querySelector('link[rel="icon"][type="image/svg+xml"]')?.getAttribute("href") ?? "/icons/tab.svg";

// The top bar floats over the landscape (the Vista look): no bar of its own,
// just the brand and glass pills. On the home page the landscape is the big
// picture; on other pages a low band of it sits behind the bar (not on book pages).
export function Shell() {
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  const loc = useLocation();
  const home = loc.pathname === "/";
  // A book page has its own banner tinted by the cover; the landscape would clash with it.
  const band = !home && !/^\/books\/\d+/.test(loc.pathname);
  useSettingFocus();
  const stats = useAhead(() => void import("../stats/StatsRoutes").catch(() => {}))("", "/stats");
  return (
    <div className={`shell ${home ? "shell-home" : ""}`}>
      {band && (
        <div className="shell-band" aria-hidden="true">
          <Landscape />
        </div>
      )}
      <header className="topbar">
        <NavLink to="/" className="brand">
          <img src={tabIcon()} alt="" width={28} height={28} />
          <span>BookServer</span>
        </NavLink>
        {/* aria-labels: narrow windows show only the icons. */}
        <nav className="nav glass">
          <NavLink to="/" end aria-label="Home">
            <Icon name="home" size={16} stroke={2.1} />
            <span>Home</span>
          </NavLink>
          <NavLink to="/library" aria-label="Library" className={({ isActive }) => (isActive || inLibrary(loc.pathname) ? "active" : "")}>
            <Icon name="books" size={16} stroke={2.1} />
            <span>Library</span>
          </NavLink>
          <NavLink to="/highlights" aria-label="Highlights">
            <Icon name="highlighter" size={16} stroke={2.1} />
            <span>Highlights</span>
          </NavLink>
          <NavLink to="/stats" aria-label="Stats" {...stats}>
            <Icon name="chart" size={16} stroke={2.1} />
            <span>Stats</span>
          </NavLink>
          <ReviewNavLink />
          <NavLink to="/settings" aria-label="Settings" title="Settings: Kobo, Hardcover sync, Activity">
            <Icon name="gear" size={16} stroke={2.1} />
            <span>Settings</span>
          </NavLink>
        </nav>
        <span className="grow" />
        {/* Right side, as in the Vista design: search, then the page's actions. */}
        <SearchBox tucked={hasOwnSearch(loc.pathname)} />
        <div className="topbar-actions" ref={setSlot} />
        <LinkBadge />
      </header>
      <main className="page">
        <TopbarSlot.Provider value={slot}>
          <Outlet />
        </TopbarSlot.Provider>
      </main>
      <JobTray />
      <UploadDropZone />
      <ImportProblems />
      <Failures />
      <ScrollRestoration />
    </div>
  );
}

/** Pages that belong to the library (a book, an author, a series, a shelf). */
function inLibrary(path: string) {
  return /^\/(books|authors|series|shelves)\//.test(path);
}

/** The library's books, authors and series tabs have their own search field; its shelves tab has none. */
function hasOwnSearch(path: string) {
  return /^\/library(\/(authors|series))?\/?$/.test(path);
}

function LinkBadge() {
  const link = useConnection((s) => s.link);
  const label = { connecting: "Connecting", live: "Live", offline: "Reconnecting" }[link];
  return (
    <span className={`link-badge glass link-${link}`} title="Live updates from the server">
      <span className="dot" /> <span className="link-label">{label}</span>
    </span>
  );
}
