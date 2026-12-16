import { useHardcoverGoals, type HardcoverGoal } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";
import { shortDay } from "../shared-time";
import "./goals.css";

// Reading goals as set on Hardcover (read only here; they change there and
// come over with the Hardcover sync). A ring per goal, with the pace.

const unit = (g: HardcoverGoal, n: number) =>
  g.metric === "book" ? `book${n === 1 ? "" : "s"}` : g.metric === "page" ? `page${n === 1 ? "" : "s"}` : g.metric;

function daysLeft(end: string) {
  const [y, m, d] = end.split("-").map(Number);
  const today = new Date();
  const t0 = new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime();
  return Math.round((new Date(y, m - 1, d).getTime() - t0) / 86_400_000);
}

function Ring({ frac, expected }: { frac: number; expected: number }) {
  const r = 42;
  const c = 2 * Math.PI * r;
  const a = Math.min(frac, 1);
  const e = Math.min(expected, 1);
  return (
    <svg className="go-ring" viewBox="0 0 100 100" aria-hidden="true">
      <circle cx="50" cy="50" r={r} className="go-track" />
      <circle cx="50" cy="50" r={r} className="go-fill" strokeDasharray={`${a * c} ${c}`} />
      {/* where an even pace would be today (the ring starts at 3 o'clock; CSS turns it to 12) */}
      <line
        x1="85" y1="50" x2="99" y2="50"
        className="go-tick"
        transform={`rotate(${e * 360} 50 50)`}
      />
    </svg>
  );
}

function GoalView({ g }: { g: HardcoverGoal }) {
  const frac = g.goal ? g.progress / g.goal : 0;
  const left = daysLeft(g.endDate);
  const done = g.progress >= g.goal;
  const n = Math.abs(g.ahead);
  const pace = done
    ? "Goal reached"
    : n < 0.5
      ? "On pace"
      : g.ahead > 0
        ? `${n.toLocaleString(undefined, { maximumFractionDigits: 1 })} ${unit(g, n)} ahead`
        : `${n.toLocaleString(undefined, { maximumFractionDigits: 1 })} ${unit(g, n)} behind`;
  return (
    <div className={`go-goal ${done ? "done" : g.ahead < -0.5 ? "behind" : ""}`}>
      <div className="go-ringbox">
        <Ring frac={frac} expected={g.goal ? g.expected / g.goal : 0} />
        <span className="go-num">
          <b>{g.progress.toLocaleString(undefined, { maximumFractionDigits: 0 })}</b>
          <small>of {g.goal.toLocaleString()}</small>
        </span>
      </div>
      <div className="go-t">
        <b>{g.description || `Read ${g.goal} ${unit(g, g.goal)}`}</b>
        <span className="go-pace">{pace}</span>
        <small>
          {left > 0 ? `${left} day${left === 1 ? "" : "s"} left` : left === 0 ? "Ends today" : "Ended"} · until{" "}
          {shortDay(g.endDate, true)}
        </small>
      </div>
    </div>
  );
}

function Goals(_: WidgetProps) {
  const { data, isPending, isError } = useHardcoverGoals();
  const now = new Date();
  const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-${String(now.getDate()).padStart(2, "0")}`;
  const current = (data ?? []).filter((g) => !g.archived && g.startDate <= today && g.endDate >= today);
  return (
    <>
      <WidgetHeader icon="target" title="Reading goal" />
      {isPending ? (
        <WidgetLoading />
      ) : isError ? (
        <WidgetEmpty title="Goals are not available">Connect Hardcover in Settings.</WidgetEmpty>
      ) : current.length === 0 ? (
        <WidgetEmpty icon="target" title="No goal right now">
          Set a reading goal on Hardcover and it shows up here after the next sync.
        </WidgetEmpty>
      ) : (
        <div className="go-list">
          {current.map((g) => (
            <GoalView key={g.id} g={g} />
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget({
  type: "goals",
  name: "Reading goal",
  desc: "Your Hardcover reading goal and whether you are on pace",
  icon: "target",
  size: { w: 4, h: 3, minW: 3, minH: 2 },
  Component: Goals,
});
