// The contract between the home board and a widget. A widget is a React
// component plus a little metadata; it gets its own options and its size, reads
// data only through the hooks in api/hooks.ts, and knows nothing about the board.
import type { ComponentType } from "react";
import type { IconName } from "../components/Icon";

/** Free-form per-widget settings, saved with the layout. Keep them small and JSON-safe. */
export type WidgetOpts = Record<string, string | number | boolean | undefined>;

/** The generic "max items" option (see WidgetDef.max): a positive number, or 0 for as many as fit. */
export const maxOpt = (opts: WidgetOpts) => Math.max(0, Math.floor(Number(opts.max) || 0));

/** Grid rows of a grid widget: one row of covers with their titles. */
export const ROW_SPAN = 4;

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
  /**
   * Default size in grid cells (12 columns; a row is about 76 px). Grid
   * widgets are small, medium or large (`w` 4, 8 or 12) and ROW_SPAN (4)
   * rows tall: a third, half or all of the row. A row's leftover space goes
   * to its widest widget (small next to medium: a third and two thirds), so
   * they must look right in every width from a third up. `minH`/`maxH`
   * only apply to `place: "bottom"` widgets, which are as tall as their
   * content.
   */
  size: { w: 4 | 8 | 12; h: number; minH?: number; maxH?: number };
  /**
   * Pixels the whole widget (with its padding) needs to show its content
   * uncut, or a function of its options. Where its width gives it less, its
   * neighbours in the row shrink, down to a third; if that is not enough it
   * moves to a row with more space. A board narrower than this can't honour
   * it, so the widget still has to cope with less. Leave it out if the
   * widget looks right from a third of a row up.
   */
  minWidth?: number | ((opts: O) => number);
  /**
   * Grid rows the widget takes where the board is narrower than its
   * `minWidth` (tablets, phones), so it can stack there what no longer fits
   * side by side. Everywhere else, and without this, a widget is one row
   * (ROW_SPAN) tall. The widget sees the result as `size.h`.
   */
  narrowRows?: (opts: O) => number;
  /**
   * The widget shows a row of items and honours `opts.max` (a number; absent
   * or 0 = as many as fit). The settings popover then shows a field for it,
   * "Max books" unless `label` says otherwise (e.g. "Max quotes").
   */
  max?: { label?: string };
  /** May the board hold more than one of this widget? */
  multi?: boolean;
  /**
   * "bottom": the board shows it after all other widgets, full width, as tall
   * as its content (at least `size.h` rows), e.g. the whole library. It is
   * not dragged or resized, only removed or set up. One per board.
   */
  place?: "bottom";
  defaults?: O;
  /** Moves options saved by an older version of the widget to the current ones (runs when a layout loads). */
  upgrade?: (opts: WidgetOpts) => WidgetOpts;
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
