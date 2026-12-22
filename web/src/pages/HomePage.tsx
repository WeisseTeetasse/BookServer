import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { Icon } from "../components/Icon";
import { TopbarActions } from "../components/TopbarActions";
import { Board, widgetElement } from "../home/Board";
import { makeItem, useHomeLayout, type LayoutSaveState } from "../home/layout";
import { Vista } from "../home/Vista";

/** What search can ask the home page for (location state). */
type HomeAsk = { arrange?: boolean; widget?: string; add?: boolean } | null;

export function HomePage() {
  const layout = useHomeLayout();
  const [arranging, setArranging] = useState(false);
  const loc = useLocation();
  const nav = useNavigate();

  // From search: start arranging, or show (and if needed add) a widget.
  // The search for the widget's element outlives the effect's re-runs (the
  // state is cleared and the layout changes right away) but not the page.
  const cancelLook = useRef<() => void>(() => {});
  useEffect(() => () => cancelLook.current(), []);
  useEffect(() => {
    const ask = loc.state as HomeAsk;
    if (!ask || !layout.items) return;
    nav(".", { replace: true, state: null });
    if (ask.arrange) setArranging(true);
    if (!ask.widget) return;
    let item = layout.items.find((i) => i.type === ask.widget);
    if (!item) {
      item = makeItem(ask.widget);
      layout.set([...layout.items, item], true);
    }
    cancelLook.current();
    cancelLook.current = lookFor(item.id);
  }, [loc.state, layout.items]);

  return (
    <div className={`home ${arranging ? "is-arranging" : ""}`}>
      <TopbarActions>
        <button
          className={`hbtn ${arranging ? "dark" : "glass"}`}
          onClick={() => setArranging(!arranging)}
          aria-pressed={arranging}
          aria-label={arranging ? "Done" : "Arrange"}
        >
          <Icon name={arranging ? "check" : "layout"} size={16} stroke={arranging ? 2.4 : 1.9} />
          <span>{arranging ? "Done" : "Arrange"}</span>
        </button>
      </TopbarActions>
      {layout.saveState !== "saved" && <UnsavedLayout state={layout.saveState} retry={layout.retry} discard={layout.discard} />}
      <Vista />
      <div className="home-board">
        {layout.items ? <Board layout={layout} arranging={arranging} setArranging={setArranging} /> : <div className="board-loading" />}
      </div>
    </div>
  );
}

/**
 * Scrolls a widget into view and flashes it once, as soon as it is on the
 * page (a widget just added mounts a frame or two later). Returns a cancel.
 */
function lookFor(id: string): () => void {
  let tries = 0;
  let raf = 0;
  let flash = 0;
  let el: HTMLElement | null = null;
  const look = () => {
    el = widgetElement(id);
    if (!el) {
      if (++tries < 120) raf = requestAnimationFrame(look);
      return;
    }
    el.scrollIntoView({ block: "center", behavior: "smooth" });
    el.classList.add("w-flash");
    flash = window.setTimeout(() => el?.classList.remove("w-flash"), 2400);
  };
  const start = window.setTimeout(look, 150); // after the router's scroll restoration
  return () => {
    window.clearTimeout(start);
    cancelAnimationFrame(raf);
    window.clearTimeout(flash);
    el?.classList.remove("w-flash");
  };
}

/** A layout edit the server has not taken (BS-60): it is kept, and the choice is the user's. */
function UnsavedLayout({ state, retry, discard }: { state: LayoutSaveState; retry: () => void; discard: () => void }) {
  const conflict = state === "conflict";
  return (
    <div className="layout-unsaved glass" role="alert">
      <Icon name={conflict ? "layout" : "upload"} size={16} stroke={2.2} />
      <span>
        {conflict
          ? "Your home was changed somewhere else while this layout was not saved."
          : "Your home layout is not saved yet. Trying again by itself."}
      </span>
      <button type="button" className="hbtn dark" onClick={retry}>
        {conflict ? "Keep this one" : "Save now"}
      </button>
      <button type="button" className="hbtn ghost" onClick={discard}>
        {conflict ? "Use the other one" : "Undo my changes"}
      </button>
    </div>
  );
}
