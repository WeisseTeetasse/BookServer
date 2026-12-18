// Files an upload could not import pop up once its import job is over.
import { act, fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { ImportProblems } from "./ImportProblems";
import { useUploads } from "../state/uploads";
import { keys } from "../api/keys";
import { job } from "../test/data";
import { renderAt, testQueryClient } from "../test/render";

const result = (failed: { file: string; error: string }[]) => ({ imported: [], duplicates: [], failed });

beforeEach(() => useUploads.setState({ uploads: [], watching: [] }));

describe("ImportProblems", () => {
  it("shows the refused files of a watched import once it is done, then stops watching it", async () => {
    const qc = testQueryClient();
    qc.setQueryData(keys.jobs, { items: [job({ id: 5, kind: "import", status: "running" })] });
    useUploads.getState().watch(5);
    renderAt(<ImportProblems />, { qc });
    await screen.findByTestId("import-problems-idle");

    act(() => {
      qc.setQueryData(keys.jobs, {
        items: [job({ id: 5, kind: "import", status: "done", result: result([{ file: "broken.epub", error: "broken EPUB, it can't be converted for the Kobo: x" }]) })],
      });
    });
    expect(await screen.findByRole("dialog", { name: "A book was not added" })).toBeTruthy();
    expect(screen.getByText("broken.epub")).toBeTruthy();
    expect(useUploads.getState().watching).toEqual([]);

    fireEvent.click(screen.getByRole("button", { name: "OK" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("stays quiet for an import without failures and for imports it does not watch", async () => {
    const qc = testQueryClient();
    qc.setQueryData(keys.jobs, {
      items: [
        job({ id: 6, kind: "import", status: "done", result: result([]) }),
        job({ id: 7, kind: "import", status: "done", result: result([{ file: "a.epub", error: "nope" }]) }),
      ],
    });
    useUploads.getState().watch(6);
    renderAt(<ImportProblems />, { qc });
    await screen.findByTestId("import-problems-idle");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(useUploads.getState().watching).toEqual([]);
  });
});
