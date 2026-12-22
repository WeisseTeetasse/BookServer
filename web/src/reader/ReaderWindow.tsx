// The web reader, a window of its own at /read/:bookId, without the app's top
// bar. The pages come from the engine (engine/); the parts around them are
// files of their own.
import { useMemo, useState } from "react";
import { useParams } from "react-router";
import { ContentsPanel } from "./ContentsPanel";
import { ReaderContext, type Panel, type Reader } from "./context";
import { HighlightLayer } from "./HighlightLayer";
import { SearchPanel } from "./SearchPanel";
import { SettingsPanel } from "./SettingsPanel";
import { TopBar } from "./TopBar";

export function ReaderWindow() {
  const bookId = Number(useParams().bookId);
  const [panel, openPanel] = useState<Panel | null>(null);
  const reader = useMemo<Reader>(
    () => ({ bookId, engine: null, panel, openPanel, lookUp: () => {}, setMarks: () => {} }),
    [bookId, panel],
  );
  return (
    <ReaderContext.Provider value={reader}>
      <div className="reader">
        <TopBar />
        <ContentsPanel />
        <SettingsPanel />
        <SearchPanel />
        <HighlightLayer />
      </div>
    </ReaderContext.Provider>
  );
}
