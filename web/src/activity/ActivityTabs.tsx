import { NavLink } from "react-router";
import { Icon } from "../components/Icon";

/** Jobs | Log switch at the top of the Activity pages. */
export function ActivityTabs() {
  return (
    <nav className="act-tabs" aria-label="Activity views">
      <NavLink to="/settings/activity" end>
        <Icon name="bolt" size={16} />
        Jobs
      </NavLink>
      <NavLink to="/settings/log">
        <Icon name="list" size={16} />
        Log
      </NavLink>
    </nav>
  );
}
