// A link to "#setting-<key>" (from search) scrolls that setting into view
// and marks it for a moment, once the page has drawn it.
import { useEffect } from "react";
import { useLocation } from "react-router";

export function useSettingFocus() {
  const { hash, pathname } = useLocation();
  useEffect(() => {
    if (!hash.startsWith("#setting-")) return;
    const id = decodeURIComponent(hash.slice(1));
    let tries = 0;
    let raf = 0;
    const look = () => {
      const el = document.getElementById(id);
      if (el) {
        el.scrollIntoView({ block: "center", behavior: "smooth" });
        el.classList.remove("setting-flash");
        void el.offsetWidth; // restart the animation
        el.classList.add("setting-flash");
        window.setTimeout(() => el.classList.remove("setting-flash"), 2400);
        return;
      }
      if (++tries < 180) raf = requestAnimationFrame(look); // up to ~3 s while data loads
    };
    raf = requestAnimationFrame(look);
    return () => cancelAnimationFrame(raf);
  }, [hash, pathname]);
}
