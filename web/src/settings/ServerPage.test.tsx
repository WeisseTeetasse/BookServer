// Settings > Server: one measurement per visit, unreadable numbers left out.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ServerPage, bytes, shortVersion, span } from "./ServerPage";
import { apiError, deferred, json, noAnswer, sent, serve } from "../test/http";
import { renderAt, testQueryClient } from "../test/render";

const info = {
  app: {
    version: "1.0", build: "abc1234", goVersion: "1.27.5", platform: "linux/arm64", container: true,
    startedAt: "2026-12-30T10:00:00Z", uptimeSeconds: 90000, memoryBytes: 52428800, peakMemoryBytes: 104857600,
    cpuSeconds: 75,
  },
  machine: {
    model: "Raspberry Pi 4 Model B", cores: 4, load: [0.5, 0.25, 0.1],
    memoryTotalBytes: 4294967296, memoryAvailableBytes: 3221225472, temperatureC: 48.3, uptimeSeconds: 7200,
  },
  storage: {
    databaseBytes: 3145728, searchIndexBytes: 1048576, booksBytes: 2147483648, coversBytes: 0, otherBytes: 0, incomplete: false,
    diskTotalBytes: 32000000000, diskFreeBytes: 16000000000,
  },
  library: { books: 433, files: 866, authors: 120, series: 40, highlights: 9, sqliteVersion: "3.50.0", contentsFilled: 83, contentsUnchecked: 0 },
  libraries: [
    { name: "github.com/google/uuid", version: "v1.6.0", direct: true },
    { name: "example.org/brought", version: "v0.0.0-20230129092748-24d4a6f8daec", direct: false },
  ],
};

const fact = (panel: string, label: string) =>
  within(screen.getByRole("region", { name: panel })).getByText(label).parentElement!;

const processor = { appPercent: 0.4, machinePercent: 12 };

function setup(answer: () => Response, qc = testQueryClient(), cpu: () => Response | Promise<Response> = () => json(processor)) {
  serve((r) => {
    if (`${r.method} ${r.path}` === "GET /api/system/info") return answer();
    if (`${r.method} ${r.path}` === "GET /api/system/processor") return cpu();
    return noAnswer(r);
  });
  return renderAt(<ServerPage />, { qc });
}

describe("Server page", () => {
  it("shows the app, the computer, storage, the library and what it is built from", async () => {
    setup(() => json(info));
    expect(await screen.findByText("build abc1234")).toBeInTheDocument();
    expect(fact("BookServer", "Version")).toHaveTextContent("1.0build abc1234");
    expect(fact("BookServer", "Memory")).toHaveTextContent("50.0 MBat most 100 MB");
    expect(fact("BookServer", "Running for")).toHaveTextContent("1 day 1 h");
    expect(fact("BookServer", "Runs")).toHaveTextContent("In a Docker container");
    expect(screen.getByText("The whole machine, not only the container")).toBeInTheDocument();
    expect(fact("Computer", "Memory in use")).toHaveTextContent("1.0 GB of 4.0 GB");
    expect(fact("Computer", "Processor temperature")).toHaveTextContent("48 °C");
    expect(fact("Storage", "Database")).toHaveTextContent("3.0 MB");
    expect(fact("Storage", "Together")).toHaveTextContent("2.0 GB");
    expect(fact("Library", "Books")).toHaveTextContent("433");
    expect(fact("Library", "Chapter lists completed")).toHaveTextContent("83");
    expect(screen.getByText("github.com/google/uuid")).toBeInTheDocument();
    expect(screen.getByText("1 more that these bring along")).toBeInTheDocument();
    expect(screen.getByText("react")).toBeInTheDocument(); // the UI's own libraries, from the build
  });

  it("shows everything else while the processor is still being watched", async () => {
    const cpu = deferred<Response>();
    setup(() => json(info), testQueryClient(), () => cpu.promise);
    expect(await screen.findByText("build abc1234")).toBeInTheDocument();
    expect(fact("Computer", "Processor now")).toHaveTextContent("…");
    cpu.resolve(json(processor));
    await waitFor(() => expect(fact("Computer", "Processor now")).toHaveTextContent("12 %"));
    expect(fact("BookServer", "Processor now")).toHaveTextContent("0.4 %");
  });

  it("leaves out what the server could not read", async () => {
    const { app, storage, library } = info;
    setup(() =>
      json({
        app: { ...app, container: false, memoryBytes: undefined, peakMemoryBytes: undefined },
        machine: { cores: 8 },
        storage: { ...storage, diskTotalBytes: undefined, diskFreeBytes: undefined },
        library,
        libraries: [],
      }),
      testQueryClient(),
      () => json({}),
    );
    expect(await screen.findByText("build abc1234")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Processor now")).toBeNull());
    for (const gone of ["Memory", "Processor now", "Model", "Memory in use", "Processor temperature", "Switched on for", "Disk free"]) {
      expect(screen.queryByText(gone)).toBeNull();
    }
    expect(screen.getByText("The whole machine, with everything running on it")).toBeInTheDocument();
  });

  it("measures again on the next visit", async () => {
    const qc = testQueryClient();
    const first = setup(() => json(info), qc);
    await screen.findByText("build abc1234");
    first.unmount();
    await new Promise((r) => setTimeout(r, 10));
    renderAt(<ServerPage />, { qc });
    await screen.findByText("build abc1234");
    expect(sent("GET", "/api/system/info")).toHaveLength(2);
  });

  it("says when it cannot measure, and tries again", async () => {
    let ok = false;
    setup(() => (ok ? json(info) : apiError(500, "disk gone")));
    expect(await screen.findByText(/Could not measure the server\. Disk gone\./)).toBeInTheDocument();
    ok = true;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("build abc1234")).toBeInTheDocument();
  });
});

describe("Server page, sizes", () => {
  it("says when some files could not be read", async () => {
    setup(() => json({ ...info, storage: { ...info.storage, incomplete: true } }));
    expect(await screen.findByText(/Some files could not be read/)).toBeInTheDocument();
  });
});

describe("number words", () => {
  it("sizes, lengths of time and versions", () => {
    expect([bytes(0), bytes(1536), bytes(314572800)]).toEqual(["0 B", "1.5 KB", "300 MB"]);
    expect([span(3.25), span(42), span(125), span(7260), span(200000)]).toEqual(["3.3 s", "42 s", "2 min 5 s", "2 h 1 min", "2 days 7 h"]);
    expect([shortVersion("v1.6.0"), shortVersion("v0.0.0-20230129092748-24d4a6f8daec"), shortVersion("1.27.5")]).toEqual([
      "1.6.0",
      "2023-01-29 (24d4a6f)",
      "1.27.5",
    ]);
  });
});
