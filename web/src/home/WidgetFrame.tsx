import { Component, memo, type CSSProperties, type ErrorInfo, type ReactNode } from "react";
import { Icon } from "../components/Icon";
import { widgetDefs } from "../widgets/registry";
import type { WidgetOpts } from "../widgets/types";
import { WIDTHS, type LayoutItem } from "./layout";

/**
 * Width a widget takes on narrow boards: on 6 columns small is half a row and
 * medium or large the whole row; on 2 columns (phones) every widget is a whole row.
 */
export function effectiveW(w: number, cols: number) {
  if (cols >= 12) return w;
  if (cols >= 6) return w <= 4 ? 3 : 6;
  return 2;
}

class Boundary extends Component<{ children: ReactNode; name: string }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidCatch(err: Error, info: ErrorInfo) {
    console.error(`widget ${this.props.name} failed`, err, info.componentStack);
  }
  render() {
    return this.state.failed ? (
      <div className="w-empty">
        <b>This widget stopped working</b>
        <small>Reload the page, or remove it while arranging.</small>
      </div>
    ) : (
      this.props.children
    );
  }
}

/** The body of a widget: its component with options merged over defaults. */
export const WidgetBody = memo(function WidgetBody({
  item,
  cols,
  arranging,
  setOpts,
}: {
  item: LayoutItem;
  cols: number;
  arranging: boolean;
  setOpts: (id: string, patch: WidgetOpts) => void;
}) {
  const def = widgetDefs[item.type];
  const opts = { ...def.defaults, ...item.opts };
  const C = def.Component;
  return (
    <div className="w-body">
      <Boundary name={def.type}>
        <C
          id={item.id}
          opts={opts}
          setOpts={(p) => setOpts(item.id, p)}
          size={{ w: effectiveW(item.w, cols), h: item.h, cols }}
          arranging={arranging}
        />
      </Boundary>
    </div>
  );
});

export function widgetTitle(item: LayoutItem) {
  const def = widgetDefs[item.type];
  return def.title ? def.title({ ...def.defaults, ...item.opts }) : def.name;
}

/** Grid placement for a tile. */
export function tileStyle(item: LayoutItem, cols: number): CSSProperties {
  return { "--w": effectiveW(item.w, cols), "--h": item.h } as CSSProperties;
}

export function TileTools({
  item,
  onGripDown,
  onGripKey,
  onSettings,
  onRemove,
  onWidth,
}: {
  item: LayoutItem;
  onGripDown?: (e: React.PointerEvent) => void;
  onGripKey?: (e: React.KeyboardEvent) => void;
  onSettings?: (e: React.MouseEvent<HTMLButtonElement>) => void;
  onRemove?: () => void;
  /** Grid widgets: pick small, medium or large. */
  onWidth?: (w: number) => void;
}) {
  const title = widgetTitle(item);
  return (
    <div className="w-tools">
      <button
        className="w-grip"
        onPointerDown={onGripDown}
        onKeyDown={onGripKey}
        title="Drag to move. Arrow keys move, Shift + left/right change the width."
        aria-label={`Move ${title}`}
      >
        <Icon name="grip" size={16} />
      </button>
      <span className="w-name">{title}</span>
      {onWidth && (
        <span className="w-widths" role="group" aria-label={`Width of ${title}`}>
          {WIDTHS.map((x) => (
            <button
              key={x.key}
              className={item.w === x.w ? "on" : ""}
              aria-pressed={item.w === x.w}
              title={x.label}
              aria-label={`${x.label} width`}
              onClick={() => onWidth(x.w)}
            >
              {x.short}
            </button>
          ))}
        </span>
      )}
      <button onClick={onSettings} title="Settings" aria-label={`Settings for ${title}`} data-wtool="settings">
        <Icon name="gear" size={15} />
      </button>
      <button onClick={onRemove} title="Remove" aria-label={`Remove ${title}`}>
        <Icon name="x" size={15} stroke={2.3} />
      </button>
    </div>
  );
}
