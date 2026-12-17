// Every widget the home board can show. To add one: create a folder next to
// this file with a component and `defineWidget({...})`, then add one import and
// one entry below. See docs/widgets.md.
import type { WidgetDef } from "./types";
import recent from "./recent/RecentlyAdded";
import shelf from "./shelf/Shelf";
import activity from "./activity/Activity";
import glance from "./glance/AtAGlance";
import review from "./review/ReviewQueue";
import nowreading from "./nowreading/NowReading";
import hclist from "./hclist/HardcoverList";
import uploads from "./uploads/Uploads";
import stats from "./stats/Stats";
import goals from "./goals/Goals";
import streak from "./streak/Streak";
import rediscover from "./rediscover/Rediscover";
import onthisday from "./onthisday/OnThisDay";
import year from "./year/YearInCovers";
import highlights from "./highlights/Highlights";
import library from "./library/LibraryWidget";

/** Order here is the order in the widget tray. */
export const widgetList: WidgetDef[] = [
  nowreading,
  hclist,
  recent,
  stats,
  goals,
  streak,
  review,
  uploads,
  rediscover,
  onthisday,
  year,
  highlights,
  library,
  shelf,
  activity,
  glance,
];

export const widgetDefs: Record<string, WidgetDef> = Object.fromEntries(widgetList.map((d) => [d.type, d]));
