// The Stats pages fetch their answers a moment before the click.
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { useStatsTaste, useStatsYear, useStatsYears } from "../api/stats";
import { json, sent, serve } from "../test/http";
import { renderAt } from "../test/render";
import { monthIn, REST_MS, useAhead, yearIn } from "./ahead";

function Links({ also }: { also?: () => void }) {
  const ahead = useAhead(also);
  return (
    <>
      <a href="#t" {...ahead("?year=2024", "/stats/taste")}>Taste</a>
      <a href="#a" {...ahead("?year=0", "/stats/year")}>All years</a>
      <a href="#h" {...ahead("?year=2023")}>2023</a>
    </>
  );
}
const over = (name: string, pointerType: string) => fireEvent.pointerEnter(screen.getByText(name), { pointerType });
const asked = (what: string) => sent("GET", `/api/stats/${what}`);

describe("fetching ahead", () => {
  it("asks when the mouse rests on a link, not when it passes over", async () => {
    serve(() => json({}));
    const also = vi.fn();
    renderAt(<Links also={also} />, { url: "/stats/habits" });
    over("Taste", "mouse");
    fireEvent.pointerLeave(screen.getByText("Taste"));
    over("2023", "mouse");
    await waitFor(() => expect(asked("habits")).toHaveLength(1)); // this page, in that year
    expect(asked("habits")[0].query.get("year")).toBe("2023");
    await new Promise((r) => setTimeout(r, 2 * REST_MS));
    expect(asked("taste")).toHaveLength(0);
    expect(also).toHaveBeenCalledTimes(1);
  });

  it("asks at once under a finger, and the page then finds the answer", async () => {
    serve(() => json({ year: 2024 }));
    function Page() {
      const [taste, years, year] = [useStatsTaste(2024), useStatsYears(), useStatsYear(2024)];
      return <p>{taste.data && years.data && year.data ? "all here" : "waiting"}</p>;
    }
    function Both() {
      const [open, setOpen] = useState(false);
      return open ? <Page /> : <><Links /><button onClick={() => setOpen(true)}>Open</button></>;
    }
    renderAt(<Both />, { url: "/stats/year" });
    over("Taste", "touch");
    over("All years", "touch");
    await waitFor(() => expect([asked("taste").length, asked("years").length]).toEqual([1, 1]));
    fireEvent.click(screen.getByText("Open"));
    expect(await screen.findByText("all here")).toBeInTheDocument();
    expect([asked("taste").length, asked("years").length, asked("year").length]).toEqual([1, 1, 1]);
  });

  it("reads the period like the pages do", () => {
    const p = (s: string) => new URLSearchParams(s);
    expect([monthIn(p("month=2026-05")), monthIn(p("month=2026-13")), monthIn(p(""))]).toEqual(["2026-05", undefined, undefined]);
    expect([yearIn(p("year=0")), yearIn(p("year=2024")), yearIn(p("year=x")), yearIn(p(""))]).toEqual([0, 2024, undefined, undefined]);
  });
});
