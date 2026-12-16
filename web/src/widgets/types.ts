// The contract between the home board and a widget. A widget is a React
// component plus a little metadata; it gets its own options and its size, reads
// data only through the hooks in api/hooks.ts, and knows nothing about the board.
import type { ComponentType } from "react";
import type { IconName } from "../components/Icon";

/** Free-form per-widget settings, saved with the layout. Keep them small and JSON-safe. */
export type WidgetOpts = Record<string, string | number | boolean | undefined>;

export interface WidgetProps<O extends WidgetOpts = WidgetOpts> {
  /** Stable id of this widget on the board (several widgets of one type can coexist). */
  id: string;
  /** The widget's options merged over its defaults. */
  opts: O;
  /** Change some options; the board saves them. */
  setOpts: (patch: Partial<O>) => void;
  /** Size in grid cells as it is shown right now (narrow screens use fewer columns). */
  size: { w: number; h: number; cols: number };
  /** True while the person arranges the board; widgets should not react to clicks then. */
  arranging: boolean;
}

/** A simple choice setting, shown as a select in the widget's settings popover. */
export interface WidgetChoice {
  key: string;
  label: string;
  choices: { value: string; label: string }[];
}

export interface WidgetDef<O extends WidgetOpts = WidgetOpts> {
  /** Stored in layouts; never rename once shipped. */
  type: string;
  name: string;
  /** One line for the widget tray. */
  desc: string;
  icon: IconName;
  /** Default size and limits in grid cells (12 columns; a row is about 76 px). */
  size: { w: number; h: number; minW?: number; maxW?: number; minH?: number; maxH?: number };
  /** May the board hold more than one of this widget? */
  multi?: boolean;
  /**
   * "bottom": the board shows it after all other widgets, full width, as tall
   * as its content (at least `size.h` rows), e.g. the whole library. It is
   * not dragged or resized, only removed or set up. One per board.
   */
  place?: "bottom";
  defaults?: O;
  /** Simple settings, rendered by the board. */
  choices?: WidgetChoice[];
  /** Custom settings UI (e.g. a picker that loads its choices from the API). */
  Settings?: ComponentType<{ opts: O; setOpts: (patch: Partial<O>) => void }>;
  /** Title for a specific instance, e.g. "Reading" for a shelf showing that status. */
  title?: (opts: O) => string;
  Component: ComponentType<WidgetProps<O>>;
}

/** Helps TypeScript keep a widget's option type while the registry holds them all. */
export function defineWidget<O extends WidgetOpts>(def: WidgetDef<O>): WidgetDef {
  return def as unknown as WidgetDef;
}
