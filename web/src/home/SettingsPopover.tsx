import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Icon } from "../components/Icon";
import { widgetDefs } from "../widgets/registry";
import type { WidgetDef, WidgetOpts } from "../widgets/types";
import { COLS, limits, type LayoutItem } from "./layout";
import { widgetTitle } from "./WidgetFrame";

const WIDTH = 270;

/** Settings for one widget: its own options, size presets, swap for another widget, remove. */
export function SettingsPopover({
  item,
  anchor,
  available,
  onClose,
  onOpts,
  onSize,
  onSwap,
  onRemove,
}: {
  item: LayoutItem;
  anchor: DOMRect;
  available: WidgetDef[];
  onClose: () => void;
  onOpts: (patch: WidgetOpts) => void;
  onSize: (w: number, h: number) => void;
  onSwap: (type: string) => void;
  onRemove: () => void;
}) {
  const def = widgetDefs[item.type];
  const opts = { ...def.defaults, ...item.opts };
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState({ left: 0, top: 0 });

  // Below the gear, or above it when there is no room below.
  useLayoutEffect(() => {
    const h = ref.current?.offsetHeight ?? 0;
    const left = Math.max(10, Math.min(anchor.right - WIDTH, window.innerWidth - WIDTH - 10));
    const below = anchor.bottom + 8 + h <= window.innerHeight - 140; // keep clear of the arrange tray
    const top = below ? anchor.bottom + 8 : Math.max(10, anchor.top - 8 - h);
    setPos({ left, top: top + window.scrollY });
  }, [anchor]);

  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target as HTMLElement;
      if (!ref.current?.contains(t) && !t.closest("[data-wtool='settings']")) onClose();
    };
    document.addEventListener("pointerdown", onDown, true);
    return () => document.removeEventListener("pointerdown", onDown, true);
  }, [onClose]);

  const l = limits(item.type);
  const sizes = (
    [
      ["S", l.minW, l.minH],
      ["M", def.size.w, def.size.h],
      ["L", Math.min(COLS, Math.max(def.size.w + 2, 6)), Math.min(l.maxH, def.size.h + 1)],
      ["Full", COLS, def.size.h],
    ] as const
  ).filter(([, w]) => w <= l.maxW);

  const Settings = def.Settings;
  return (
    <div className="w-pop" ref={ref} style={{ left: pos.left, top: pos.top, width: WIDTH }} role="dialog" aria-label={`Settings for ${def.name}`}>
      <div className="w-pop-h">
        <Icon name={def.icon} size={16} />
        <b>{widgetTitle(item)}</b>
        <button onClick={onClose} aria-label="Close">
          <Icon name="x" size={15} stroke={2.3} />
        </button>
      </div>
      {def.choices?.map((c) => (
        <label key={c.key}>
          {c.label}
          <select value={String(opts[c.key] ?? c.choices[0]?.value)} onChange={(e) => onOpts({ [c.key]: e.target.value })}>
            {c.choices.map((ch) => (
              <option key={ch.value} value={ch.value}>
                {ch.label}
              </option>
            ))}
          </select>
        </label>
      ))}
      {Settings && <Settings opts={opts} setOpts={onOpts} />}
      <label>
        Size
        <span className="w-pop-sizes">
          {sizes.map(([name, w, h]) => (
            <button key={name} className={item.w === w && item.h === h ? "on" : ""} onClick={() => onSize(w, h)}>
              {name}
            </button>
          ))}
        </span>
      </label>
      {available.length > 0 && (
        <label>
          Swap for
          <select value="" onChange={(e) => e.target.value && onSwap(e.target.value)}>
            <option value="">Keep {def.name}</option>
            {available.map((d) => (
              <option key={d.type} value={d.type}>
                {d.name}
              </option>
            ))}
          </select>
        </label>
      )}
      <button className="w-pop-rm" onClick={onRemove}>
        <Icon name="trash" size={15} /> Remove from home
      </button>
    </div>
  );
}
