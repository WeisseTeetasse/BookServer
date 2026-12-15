import { useState } from "react";
import { Icon } from "../components/Icon";
import { TopbarActions } from "../components/TopbarActions";
import { Board } from "../home/Board";
import { useHomeLayout } from "../home/layout";
import { Vista } from "../home/Vista";

export function HomePage() {
  const layout = useHomeLayout();
  const [arranging, setArranging] = useState(false);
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
