// Page colour, text size, font, margins, line spacing and the window.
import type { ReactNode } from "react";
import { useReader } from "./context";
import { FONTS, type Margin, SIZE, THEMES, TWO_PAGES, type Paper, type WindowStyle } from "./settings";
import { useView } from "./view";

const FONT_NAMES: Record<keyof typeof FONTS, string> = { book: "Book", iowan: "Iowan", charter: "Charter", georgia: "Georgia", sans: "Sans" };
const PAPERS: [Paper, string][] = [["light", "Light"], ["sepia", "Sepia"], ["dark", "Dark"]];
const MARGINS: [Margin, string][] = [["narrow", "Narrow"], ["normal", "Normal"], ["wide", "Wide"]];
const SPACING: [number, string][] = [[1.45, "Tight"], [1.6, "Normal"], [1.8, "Loose"]];
const WINDOWS: [WindowStyle, string][] = [["book", "Open book"], ["full", "Whole window"]];

export function SettingsPanel() {
  const { panel } = useReader();
  return panel === "settings" ? <Settings /> : null;
}

function Settings() {
  const { settings, change, width } = useView();
  return (
    <aside className="reader-panel reader-glass reader-panel-right reader-set" aria-label="Text and page">
      <Group label="Page">
        <div className="reader-pap">
          {PAPERS.map(([paper, name]) => (
            <button
              type="button"
              key={paper}
              aria-pressed={settings.paper === paper}
              style={{ background: THEMES[paper].page, color: THEMES[paper].ink }}
              onClick={() => change({ paper })}
            >
              {name}
            </button>
          ))}
        </div>
      </Group>
      <Group label="Text size">
        <div className="reader-seg">
          <button type="button" aria-label="Smaller text" disabled={settings.size <= SIZE.min} onClick={() => change({ size: settings.size - 1 })}>
            <span style={{ font: "600 14px var(--serif)" }}>A</span>
          </button>
          <output aria-label="Text size">{settings.size}</output>
          <button type="button" aria-label="Larger text" disabled={settings.size >= SIZE.max} onClick={() => change({ size: settings.size + 1 })}>
            <span style={{ font: "600 22px var(--serif)" }}>A</span>
          </button>
        </div>
      </Group>
      <Group label="Font">
        <div className="reader-seg">
          {Object.keys(FONTS).map((font) => (
            <button
              type="button"
              key={font}
              aria-pressed={settings.font === font}
              style={{ fontFamily: FONTS[font] ?? "var(--serif)" }}
              onClick={() => change({ font })}
            >
              {FONT_NAMES[font]}
            </button>
          ))}
        </div>
      </Group>
      <Choice label="Margins" value={settings.margin} options={MARGINS} pick={(margin) => change({ margin })} />
      <Choice label="Line spacing" value={settings.lineHeight} options={SPACING} pick={(lineHeight) => change({ lineHeight })} />
      {width > TWO_PAGES && (
        <Choice label="Window" value={settings.window} options={WINDOWS} pick={(window) => change({ window })} />
      )}
    </aside>
  );
}

function Group({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="reader-lbl" role="group" aria-label={label}>
      <span aria-hidden="true">{label}</span>
      {children}
    </div>
  );
}

function Choice<T extends string | number>({ label, value, options, pick }: {
  label: string;
  value: T;
  options: [T, string][];
  pick(v: T): void;
}) {
  return (
    <Group label={label}>
      <div className="reader-seg">
        {options.map(([v, name]) => (
          <button type="button" key={v} aria-pressed={value === v} onClick={() => pick(v)}>
            {name}
          </button>
        ))}
      </div>
    </Group>
  );
}
