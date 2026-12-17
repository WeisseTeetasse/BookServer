// When the server answers with an error and nothing is cached, a home widget says so and offers a retry;
// it never shows its empty message ("No books yet", "All caught up") as if there were nothing (owner, 2026-12-17).
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { ComponentType } from "react";
import { widgetDefs, widgetList } from "./registry";
import type { WidgetOpts, WidgetProps } from "./types";
import { apiError, sent, serve } from "../test/http";
import { page } from "../test/data";
import { renderAt } from "../test/render";

function show(type: string, opts: WidgetOpts = {}) {
  const def = widgetDefs[type];
  const C = def.Component as ComponentType<WidgetProps>;
  return renderAt(<C id="w1" opts={{ ...def.defaults, ...opts }} setOpts={() => {}} size={{ w: 8, h: 4, cols: 12 }} arranging={false} />);
}

// Every grid widget whose content comes from the server, with the empty message it must not show on an error.
const CASES: { type: string; opts?: WidgetOpts; empty?: string }[] = [
  { type: "recent", empty: "No books yet" },
  { type: "nowreading", empty: "Nothing on the go" },
  { type: "review", empty: "All caught up" },
  { type: "activity", empty: "All quiet" },
  { type: "onthisday", empty: "A quiet week" },
  { type: "year", empty: "No finished books yet" },
  { type: "rediscover", empty: "Nothing waiting" },
  { type: "goals", empty: "No goal right now" },
  { type: "hclist", empty: "Nothing here yet" },
  { type: "shelf", empty: "Nothing here yet" },
  { type: "highlights" },
  { type: "streak" },
  { type: "stats" },
  { type: "glance" },
];

describe("home widgets on a server error", () => {
  it("covers every grid widget that loads from the server (uploads shows local uploads first; library has its own page)", () => {
    const covered = new Set(CASES.map((c) => c.type));
    expect(widgetList.map((d) => d.type).filter((t) => !covered.has(t)).sort()).toEqual(["library", "uploads"]);
  });

  it.each(CASES)("$type shows an error with a retry, not its empty message", async ({ type, opts, empty }) => {
    serve(() => apiError(500));
    show(type, opts);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn’t load this");
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    if (empty) expect(screen.queryByText(empty)).toBeNull();
    expect(document.querySelector('[aria-busy="true"]')).toBeNull();
  });

  it("asks again on Try again and shows the answer", async () => {
    serve(() => apiError(500));
    show("recent");
    await screen.findByRole("alert");
    const before = sent("GET", "/api/books").length;
    serve({ "GET /api/books": page([], 0) });
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("No books yet")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    await waitFor(() => expect(sent("GET", "/api/books").length).toBe(before + 1));
  });
});

describe("widget sizes", () => {
  it("every grid widget defaults to small, medium or large and one row tall (docs/widgets.md)", () => {
    for (const d of widgetList.filter((d) => d.place !== "bottom")) {
      expect([4, 8, 12], d.type).toContain(d.size.w);
      expect(d.size.h, d.type).toBe(4);
      expect(Object.keys(d.size).sort(), d.type).toEqual(["h", "w"]);
    }
  });
});
