import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { Icon } from "../components/Icon";
import { TopbarActions } from "../components/TopbarActions";
import { Board } from "../home/Board";
import { makeItem, useHomeLayout } from "../home/layout";
import { Vista } from "../home/Vista";

/** What search can ask the home page for (location state). */
type HomeAsk = { arrange?: boolean; widget?: string; add?: boolean } | null;

export function HomePage() {
  const layout = useHomeLayout();
  const [arranging, setArranging] = useState(false);
  const loc = useLocation();
  const nav = useNavigate();

  // From search: start arranging, or show (and if needed add) a widget.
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
    const id = item.id;
    let tries = 0;
    const look = () => {
      const el = document.querySelector<HTMLElement>(`[data-wid="${id}"]`);
      if (!el) {
        if (++tries < 120) requestAnimationFrame(look);
        return;
      }
      el.scrollIntoView({ block: "center", behavior: "smooth" });
      el.classList.add("w-flash");
      window.setTimeout(() => el.classList.remove("w-flash"), 2400);
    };
    window.setTimeout(look, 150); // after the router's scroll restoration
  }, [loc.state, layout.items]);

  return (
    <div className={`home ${arranging ? "is-arranging" : ""}`}>
      <TopbarActions>
        <button
          className={`hbtn ${arranging ? "dark" : "glass"}`}
          onClick={() => setArranging(!arranging)}
          aria-pressed={arranging}
        >
          <Icon name={arranging ? "check" : "layout"} size={16} stroke={arranging ? 2.4 : 1.9} />
          <span>{arranging ? "Done" : "Arrange"}</span>
        </button>
      </TopbarActions>
      <Vista />
      <div className="home-board">
        {layout.items ? <Board layout={layout} arranging={arranging} setArranging={setArranging} /> : <div className="board-loading" />}
      </div>
    </div>
  );
}
