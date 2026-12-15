// Every widget the home board can show. To add one: create a folder next to
// this file with a component and `defineWidget({...})`, then add one import and
// one entry below. See docs/widgets.md.
import type { WidgetDef } from "./types";
import recent from "./recent/RecentlyAdded";
import shelf from "./shelf/Shelf";
import activity from "./activity/Activity";
import glance from "./glance/AtAGlance";
import review from "./review/ReviewQueue";

/** Order here is the order in the widget tray. */
export const widgetList: WidgetDef[] = [
  recent,
  shelf,
  activity,
  glance,
  review,
];

export const widgetDefs: Record<string, WidgetDef> = Object.fromEntries(widgetList.map((d) => [d.type, d]));
