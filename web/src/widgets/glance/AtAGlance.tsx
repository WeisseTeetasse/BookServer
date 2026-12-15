import { Link } from "react-router";
import type { ReadingStatus } from "../../api/client";
import { useBooks } from "../../api/hooks";
import { defineWidget, type WidgetProps } from "../types";
import { WidgetHeader } from "../shared";

function useCount(status?: ReadingStatus) {
  return useBooks({ status, limit: 1 }).data?.total;
}

function Stat({ label, value }: { label: string; value?: number }) {
  return (
    <Link to="/library" className="gl-stat">
      <b>{value ?? "–"}</b>
      <small>{label}</small>
    </Link>
  );
}

function AtAGlance(_: WidgetProps) {
  const all = useCount();
  const reading = useCount("reading");
  const want = useCount("want");
  const read = useCount("read");
  return (
    <>
      <WidgetHeader icon="chart" title="At a glance" />
      <div className="gl">
        <Stat label="books" value={all} />
        <Stat label="reading" value={reading} />
        <Stat label="want to read" value={want} />
        <Stat label="finished" value={read} />
      </div>
    </>
  );
}

export default defineWidget({
  type: "glance",
  name: "At a glance",
  desc: "How many books you have, are reading and have finished",
  icon: "chart",
  size: { w: 4, h: 2, minW: 2, minH: 2, maxH: 4 },
  Component: AtAGlance,
});
