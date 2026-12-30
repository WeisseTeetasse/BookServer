// Settings > Server: what the server is, what it uses and what it keeps.
// GET /system/info measures once, each time the page is opened. A number the
// server could not read is left out.
import type { ReactNode } from "react";
import { useSystemInfo, useSystemProcessor } from "../api/hooks";
import { failed, reason, sentence } from "../api/queryClient";
import type { components } from "../api/schema";
import "./server.css";

type Info = components["schemas"]["SystemInfo"];

export function ServerPage() {
  const q = useSystemInfo();
  return (
    <div className="server-page">
      <header className="server-head">
        <h1>Server</h1>
        {q.data && !q.isFetching && <p className="muted small">Measured when you opened this page</p>}
        {!q.data && q.isFetching && <p className="muted small" role="status">Measuring…</p>}
      </header>
      {failed(q) && (
        <p className="error">
          Could not measure the server. {sentence(reason(q.error))}{" "}
          <button className="link-btn" onClick={() => void q.refetch()}>Try again</button>
        </p>
      )}
      {q.data && <Panels info={q.data} />}
    </div>
  );
}

function Panels({ info }: { info: Info }) {
  const processor = useSystemProcessor(true);
  // A row that is there from the start, so nothing jumps when it arrives.
  const measuring = processor.isPending;
  const appCpu = processor.data?.appPercent;
  const machineCpu = processor.data?.machinePercent;
  const { app, machine, storage, library } = info;
  const used =
    machine.memoryTotalBytes !== undefined && machine.memoryAvailableBytes !== undefined
      ? machine.memoryTotalBytes - machine.memoryAvailableBytes
      : undefined;
  const data = storage.databaseBytes + storage.searchIndexBytes + storage.booksBytes + storage.coversBytes + storage.otherBytes;
  const direct = info.libraries.filter((l) => l.direct);
  const indirect = info.libraries.filter((l) => !l.direct);
  return (
    <div className="server-grid">
      <Panel title="BookServer" note="The server program on its own">
        <Row label="Version">
          {app.version}
          {app.build && <small>build {app.build}</small>}
        </Row>
        <Row label="Running for">{span(app.uptimeSeconds)}</Row>
        <Row label="Started">{new Date(app.startedAt).toLocaleString()}</Row>
        {app.memoryBytes !== undefined && (
          <Row label="Memory">
            {bytes(app.memoryBytes)}
            {app.peakMemoryBytes !== undefined && <small>at most {bytes(app.peakMemoryBytes)}</small>}
          </Row>
        )}
        {(measuring || appCpu !== undefined) && (
          <Row label="Processor now">{appCpu === undefined ? "…" : percent(appCpu)}</Row>
        )}
        <Row label="Processor time since start">{span(app.cpuSeconds)}</Row>
        <Row label="Runs">{app.container ? "In a Docker container" : "Directly on the computer"}</Row>
      </Panel>

      <Panel
        title="Computer"
        note={app.container ? "The whole machine, not only the container" : "The whole machine, with everything running on it"}
      >
        {machine.model && <Row label="Model">{machine.model}</Row>}
        <Row label="Processor cores">{machine.cores}</Row>
        {(measuring || machineCpu !== undefined) && (
          <Row label="Processor now" meter={(machineCpu ?? 0) / 100}>
            {machineCpu === undefined ? "…" : percent(machineCpu)}
          </Row>
        )}
        {used !== undefined && machine.memoryTotalBytes !== undefined && (
          <Row label="Memory in use" meter={used / machine.memoryTotalBytes}>
            {bytes(used)} of {bytes(machine.memoryTotalBytes)}
          </Row>
        )}
        {machine.load && (
          <Row label="Load (1, 5, 15 min)">{machine.load.map((n) => n.toFixed(2)).join("  ·  ")}</Row>
        )}
        {machine.temperatureC !== undefined && <Row label="Processor temperature">{Math.round(machine.temperatureC)} °C</Row>}
        {machine.uptimeSeconds !== undefined && <Row label="Switched on for">{span(machine.uptimeSeconds)}</Row>}
        <Row label="System">{app.platform}</Row>
      </Panel>

      <Panel title="Storage" note="What the data folder holds">
        {storage.incomplete && <p className="error small">Some files could not be read, so these sizes are too small.</p>}
        <Row label="Database">{bytes(storage.databaseBytes)}</Row>
        <Row label="Search index">{bytes(storage.searchIndexBytes)}</Row>
        <Row label="Book files">{bytes(storage.booksBytes)}</Row>
        <Row label="Covers">{bytes(storage.coversBytes)}</Row>
        <Row label="Other">{bytes(storage.otherBytes)}</Row>
        <Row label="Together"><b>{bytes(data)}</b></Row>
        {storage.diskTotalBytes !== undefined && storage.diskFreeBytes !== undefined && storage.diskTotalBytes > 0 && (
          <Row label="Disk free" meter={1 - storage.diskFreeBytes / storage.diskTotalBytes}>
            {bytes(storage.diskFreeBytes)} of {bytes(storage.diskTotalBytes)}
          </Row>
        )}
      </Panel>

      <Panel title="Library" note="What the database knows">
        <Row label="Books">{library.books.toLocaleString()}</Row>
        <Row label="Book files">{library.files.toLocaleString()}</Row>
        <Row label="Authors">{library.authors.toLocaleString()}</Row>
        <Row label="Series">{library.series.toLocaleString()}</Row>
        <Row label="Highlights and notes">{library.highlights.toLocaleString()}</Row>
        <Row label="Chapter lists completed">
          {library.contentsFilled.toLocaleString()}
          {library.contentsUnchecked > 0 && <small>{library.contentsUnchecked.toLocaleString()} still to check</small>}
        </Row>
      </Panel>

      <section className="panel server-libs" aria-labelledby="server-libs">
        <h2 id="server-libs">Built with</h2>
        <div className="server-lib-cols">
          <div>
            <h3 className="sub">Server</h3>
            <Modules items={[{ name: "Go", version: app.goVersion }, { name: "SQLite", version: library.sqliteVersion }, ...direct]} />
            {indirect.length > 0 && (
              <details>
                <summary>{indirect.length} more that these bring along</summary>
                <Modules items={indirect} />
              </details>
            )}
          </div>
          <div>
            <h3 className="sub">Web page</h3>
            <Modules items={__WEB_LIBRARIES__} />
          </div>
        </div>
      </section>
    </div>
  );
}

function Panel({ title, note, children }: { title: string; note: string; children: ReactNode }) {
  const id = `server-${title.toLowerCase()}`;
  return (
    <section className="panel" aria-labelledby={id}>
      <h2 id={id}>{title}</h2>
      <p className="muted small">{note}</p>
      <dl className="facts">{children}</dl>
    </section>
  );
}

/** One fact; `meter` (0 to 1) draws how full it is. */
function Row({ label, meter, children }: { label: string; meter?: number; children: ReactNode }) {
  return (
    <div className="fact">
      <dt>{label}</dt>
      <dd>{children}</dd>
      {meter !== undefined && (
        <div className="bar" aria-hidden="true">
          <div className="bar-fill" style={{ width: `${Math.round(Math.min(1, Math.max(0, meter)) * 100)}%` }} />
        </div>
      )}
    </div>
  );
}

function Modules({ items }: { items: { name: string; version: string }[] }) {
  return (
    <ul className="modules">
      {items.map((m) => (
        <li key={m.name}>
          <span>{m.name}</span>
          <span>{shortVersion(m.version)}</span>
        </li>
      ))}
    </ul>
  );
}

/** "v1.2.3" as "1.2.3"; an untagged module's long version as its date and commit. */
export function shortVersion(v: string): string {
  const pseudo = /^v?[\d.]+-(?:.*\.)?(\d{4})(\d{2})(\d{2})\d{6}-([0-9a-f]{7})[0-9a-f]*(\+incompatible)?$/.exec(v);
  if (pseudo) return `${pseudo[1]}-${pseudo[2]}-${pseudo[3]} (${pseudo[4]})`;
  return v.replace(/^v/, "").replace(/\+incompatible$/, "");
}

export function bytes(n: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(i === 0 || n >= 100 ? 0 : 1)} ${units[i]}`;
}

/** A length of time in its two largest units: "3 days 4 h", "5 min 2 s". */
export function span(seconds: number): string {
  const s = Math.floor(seconds);
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d > 0) return `${d} ${d === 1 ? "day" : "days"} ${h} h`;
  if (h > 0) return `${h} h ${m} min`;
  if (m > 0) return `${m} min ${s % 60} s`;
  return seconds < 10 ? `${seconds.toFixed(1)} s` : `${s} s`;
}

const percent = (p: number) => `${p < 10 ? p.toFixed(1) : Math.round(p)} %`;
