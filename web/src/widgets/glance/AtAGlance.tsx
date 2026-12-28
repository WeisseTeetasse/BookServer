import { Link } from "react-router";
import type { ReadingStatus } from "../../api/client";
import { useBooks } from "../../api/hooks";
import { defineWidget, type WidgetProps } from "../types";
import { failed, WidgetError, WidgetHeader } from "../shared";

function useCount(status?: ReadingStatus) {
  return useBooks({ status, limit: 1 });
}

function Stat({ label, value, status }: { label: string; value?: number; status?: ReadingStatus }) {
  return (
    <Link to={status ? `/library?status=${status}` : "/library"} className="gl-stat">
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
  const counts = [all, reading, want, read];
  return (
    <>
      <WidgetHeader icon="chart" title="At a glance" />
      {counts.some(failed) ? (
        <WidgetError onRetry={() => Promise.all(counts.filter((c) => c.isError).map((c) => c.refetch()))} />
      ) : (
        <div className="gl">
          <Stat label="books" value={all.data?.total} />
          <Stat label="reading" value={reading.data?.total} status="reading" />
          <Stat label="want to read" value={want.data?.total} status="want" />
          <Stat label="read" value={read.data?.total} status="read" />
        </div>
      )}
    </>
  );
}

export default defineWidget({
  type: "glance",
  name: "At a glance",
  desc: "How many books you have, are reading and have read",
  icon: "chart",
  size: { w: 4, h: 4 },
  Component: AtAGlance,
});
