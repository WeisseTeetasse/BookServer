// Dropping files on the window: books go up in one upload, and a drop that
// sends nothing always says why (it used to fail silently in Safari).
import { act, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { UploadDropZone } from "./UploadDropZone";
import { useUploads } from "../state/uploads";
import { renderAt } from "../test/render";
import { FakeXHR } from "../test/xhr";

const file = (name: string) => new File([new Uint8Array(4)], name);
/** An entry whose file() fails, as Safari answers once the drop event is over. */
const brokenEntry = (name: string) => ({
  isFile: true,
  isDirectory: false,
  name,
  file: (_ok: unknown, fail: (e: Error) => void) => fail(new DOMException("Path does not exist", "NotFoundError")),
});

function dropOnWindow(dt: Partial<DataTransfer>) {
  const e = new Event("drop", { bubbles: true, cancelable: true }) as DragEvent;
  Object.defineProperty(e, "dataTransfer", { value: { types: ["Files"], ...dt } });
  act(() => {
    window.dispatchEvent(e);
  });
  return e;
}
const items = (files: File[]) =>
  files.map((f) => ({ kind: "file", webkitGetAsEntry: () => brokenEntry(f.name), getAsFile: () => f }));

beforeEach(() => {
  FakeXHR.all = [];
  vi.stubGlobal("XMLHttpRequest", FakeXHR);
  useUploads.setState({ uploads: [] });
});

describe("UploadDropZone", () => {
  it("sends every dropped EPUB in one upload, even when the browser's entries cannot read them", async () => {
    renderAt(<UploadDropZone />);
    const files = [file("a.epub"), file("b.kepub"), file("c.epub")];
    const e = dropOnWindow({ items: items(files) as unknown as DataTransferItemList, files: files as unknown as FileList });
    expect(e.defaultPrevented).toBe(true);
    await waitFor(() => expect(FakeXHR.all).toHaveLength(1));
    expect(FakeXHR.last.body!.getAll("files").map((f) => (f as File).name)).toEqual(["a.epub", "b.kepub", "c.epub"]);
    expect(await screen.findByText("Sending 3 files")).toBeInTheDocument();
  });

  it("says why when nothing in the drop is a book", async () => {
    renderAt(<UploadDropZone />);
    const files = [file("notes.txt")];
    dropOnWindow({ items: items(files) as unknown as DataTransferItemList, files: files as unknown as FileList });
    expect(await screen.findByText("Only EPUB files can be added.")).toBeInTheDocument();
    expect(FakeXHR.all).toHaveLength(0);
  });

  it("shows an error instead of doing nothing when the drop cannot be read at all", async () => {
    renderAt(<UploadDropZone />);
    const throwing = { get length(): number { throw new Error("gone"); } };
    dropOnWindow({ items: throwing as unknown as DataTransferItemList });
    expect(await screen.findByText(/could not be read/)).toBeInTheDocument();
    expect(FakeXHR.all).toHaveLength(0);
  });
});
