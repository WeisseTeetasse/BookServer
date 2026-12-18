// Uploads (api/uploads.ts): multipart POST with byte progress over XHR, server errors, abort, the uploads store and jobs cache, dropped folders.
import { act, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { abortUpload, filesFromDrop, uploadBooks, useUploadBooks } from "./uploads";
import { keys } from "./keys";
import type { Job } from "./client";
import { useUploads } from "../state/uploads";
import { job } from "../test/data";
import { renderHookWithQuery } from "../test/render";
import { FakeXHR } from "../test/xhr";

const epub = (name: string, bytes: number) => new File([new Uint8Array(bytes)], name, { type: "application/epub+zip" });

beforeEach(() => {
  FakeXHR.all = [];
  vi.stubGlobal("XMLHttpRequest", FakeXHR);
  useUploads.setState({ uploads: [] });
});

describe("uploadBooks", () => {
  it("posts every file as `files` in one multipart request and resolves with the import job on 202", async () => {
    const files = [epub("a.epub", 10), epub("b.kepub", 20)];
    const p = uploadBooks(files);
    const x = FakeXHR.last;
    expect(x.method).toBe("POST");
    expect(new URL(x.url, location.href).pathname).toBe("/api/uploads");
    expect(new URL(x.url, location.href).search).toBe("");
    expect(x.body!.getAll("files").map((f) => (f as File).name)).toEqual(["a.epub", "b.kepub"]);
    const j = job({ id: 77, kind: "import", status: "queued" });
    x.respond(202, j);
    await expect(p).resolves.toEqual(j);
  });

  it("reports the bytes sent while it can measure them", async () => {
    const seen: [number, number][] = [];
    const p = uploadBooks([epub("a.epub", 100)], { onProgress: (l, t) => seen.push([l, t]) });
    FakeXHR.last.progress(10, 100);
    FakeXHR.last.progress(5, 0, false);
    FakeXHR.last.progress(100, 100);
    FakeXHR.last.respond(202, job());
    await p;
    expect(seen).toEqual([
      [10, 100],
      [100, 100],
    ]);
  });

  it("asks the server to just add look-alike books when told to", () => {
    void uploadBooks([epub("a.epub", 1)], { duplicates: "add" }).catch(() => {});
    expect(new URL(FakeXHR.last.url, location.href).searchParams.get("duplicates")).toBe("add");
  });

  it("fails with the server's message, or the status when there is none", async () => {
    const a = uploadBooks([epub("a.epub", 1)]);
    FakeXHR.last.respond(413, { error: "upload too large" });
    await expect(a).rejects.toThrow("upload too large");
    const b = uploadBooks([epub("a.epub", 1)]);
    FakeXHR.last.respond(500, null);
    await expect(b).rejects.toThrow("500");
  });

  it("fails when the server cannot be reached", async () => {
    const p = uploadBooks([epub("a.epub", 1)]);
    FakeXHR.last.onerror?.();
    await expect(p).rejects.toThrow(/connection/);
  });

  it("stops sending when its signal aborts, with an AbortError", async () => {
    const ctl = new AbortController();
    const p = uploadBooks([epub("a.epub", 1)], { signal: ctl.signal });
    ctl.abort();
    expect(FakeXHR.last.aborted).toBe(true);
    await expect(p).rejects.toMatchObject({ name: "AbortError" });
  });
});

describe("useUploadBooks", () => {
  it("follows one upload in the store from sending to sent, then puts the job in the jobs list", async () => {
    const { result, qc } = renderHookWithQuery(() => useUploadBooks());
    qc.setQueryData(keys.jobs, { items: [job({ id: 1, status: "done" })] });
    act(() => result.current.mutate({ files: [epub("Quiet Harbour.epub", 3000)] }));
    await waitFor(() => expect(useUploads.getState().uploads).toHaveLength(1));
    expect(useUploads.getState().uploads[0]).toMatchObject({ label: "Quiet Harbour.epub", files: 1, loaded: 0, total: 3000, state: "sending" });

    act(() => FakeXHR.last.progress(1200, 3100));
    expect(useUploads.getState().uploads[0]).toMatchObject({ loaded: 1200, total: 3100 });

    const j = job({ id: 9, kind: "import", status: "queued" });
    act(() => FakeXHR.last.respond(202, j));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(useUploads.getState().uploads[0]).toMatchObject({ state: "sent", jobId: 9, loaded: 3000 });
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items.map((x) => x.id)).toEqual([9, 1]);
  });

  it("works on plain http, where the browser offers no crypto.randomUUID (the server on the home network)", async () => {
    vi.stubGlobal("crypto", { getRandomValues: crypto.getRandomValues.bind(crypto) });
    try {
      const { result } = renderHookWithQuery(() => useUploadBooks());
      act(() => result.current.mutate({ files: [epub("a.epub", 10)] }));
      act(() => result.current.mutate({ files: [epub("b.epub", 10)] }));
      await waitFor(() => expect(FakeXHR.all).toHaveLength(2));
      const ids = useUploads.getState().uploads.map((u) => u.id);
      expect(ids).toHaveLength(2);
      expect(new Set(ids).size).toBe(2);
      expect(useUploads.getState().uploads.every((u) => u.state === "sending")).toBe(true);
    } finally {
      vi.unstubAllGlobals();
      vi.stubGlobal("XMLHttpRequest", FakeXHR);
    }
  });

  it("labels several files by their number and adds up their sizes", async () => {
    const { result } = renderHookWithQuery(() => useUploadBooks());
    act(() => result.current.mutate({ files: [epub("a.epub", 100), epub("b.epub", 250), epub("c.epub", 50)] }));
    await waitFor(() => expect(useUploads.getState().uploads).toHaveLength(1));
    expect(useUploads.getState().uploads[0]).toMatchObject({ label: "3 files", files: 3, total: 400 });
  });

  it("marks a failed upload with the server's message", async () => {
    const { result } = renderHookWithQuery(() => useUploadBooks());
    act(() => result.current.mutate({ files: [epub("a.epub", 10)], duplicates: "add" }));
    await waitFor(() => expect(FakeXHR.all).toHaveLength(1));
    expect(FakeXHR.last.url).toContain("duplicates=add");
    act(() => FakeXHR.last.respond(400, { error: "not an EPUB" }));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(useUploads.getState().uploads[0]).toMatchObject({ state: "failed", error: "not an EPUB" });
  });

  it("stops an upload still sending when asked, and marks it aborted", async () => {
    const { result } = renderHookWithQuery(() => useUploadBooks());
    act(() => result.current.mutate({ files: [epub("a.epub", 10)] }));
    await waitFor(() => expect(useUploads.getState().uploads).toHaveLength(1));
    const id = useUploads.getState().uploads[0].id;
    act(() => abortUpload(id));
    expect(FakeXHR.last.aborted).toBe(true);
    await waitFor(() => expect(useUploads.getState().uploads[0].state).toBe("aborted"));
  });
});

describe("filesFromDrop", () => {
  type Entry = {
    isFile: boolean;
    isDirectory: boolean;
    name: string;
    file?: (ok: (f: File) => void, fail: (e: Error) => void) => void;
    createReader?: () => { readEntries: (ok: (e: Entry[]) => void) => void };
  };
  const fileEntry = (f: File): Entry => ({ isFile: true, isDirectory: false, name: f.name, file: (ok) => ok(f) });
  /** An entry whose file() fails, as Safari answers for Finder drops once the drop event is over. */
  const brokenEntry = (name: string): Entry => ({
    isFile: true,
    isDirectory: false,
    name,
    file: (_ok, fail) => fail(new DOMException("Path does not exist", "NotFoundError")),
  });
  /** A folder whose reader hands out its entries in batches, like the browser (about 100 at a time). */
  const dirEntry = (name: string, children: Entry[], batch = 2): Entry => ({
    isFile: false,
    isDirectory: true,
    name,
    createReader: () => {
      let i = 0;
      return {
        readEntries: (ok) => {
          const out = children.slice(i, i + batch);
          i += batch;
          ok(out);
        },
      };
    },
  });
  /** A dropped item: a plain file (getAsFile answers) or a folder (only its entry is useful). */
  type Item = { entry: Entry | null; file: File | null };
  const fileItem = (f: File, entry: Entry | null = fileEntry(f)): Item => ({ entry, file: f });
  const dirItem = (entry: Entry): Item => ({ entry, file: null });
  const drop = (items: Item[], files: File[] = items.flatMap((i) => (i.file ? [i.file] : []))) =>
    ({
      items: items.map((i) => ({ kind: "file", webkitGetAsEntry: () => i.entry, getAsFile: () => i.file })),
      files,
    }) as unknown as DataTransfer;

  it("collects the files of dropped folders, nested ones too, past one batch of entries", async () => {
    const [a, b, c, d, e] = ["a.epub", "b.epub", "c.epub", "d.epub", "e.epub"].map((n) => epub(n, 1));
    const tree = dirEntry("Books", [fileEntry(a), fileEntry(b), dirEntry("More", [fileEntry(c)]), fileEntry(d)]);
    const out = await filesFromDrop(drop([dirItem(tree), fileItem(e)]));
    expect(out.files.map((f) => f.name).sort()).toEqual(["a.epub", "b.epub", "c.epub", "d.epub", "e.epub"]);
    expect(out.unreadable).toBe(0);
  });

  it("keeps every dropped file when the browser's entries cannot read them (Safari, several files from Finder)", async () => {
    const files = ["a.epub", "b.epub", "c.epub"].map((n) => epub(n, 1));
    const out = await filesFromDrop(drop(files.map((f) => fileItem(f, brokenEntry(f.name)))));
    expect(out.files).toEqual(files);
    expect(out.unreadable).toBe(0);
  });

  it("counts files inside a folder it cannot read and still returns the rest", async () => {
    const [a, b] = ["a.epub", "b.epub"].map((n) => epub(n, 1));
    const tree = dirEntry("Books", [fileEntry(a), brokenEntry("lost.epub"), fileEntry(b)]);
    const out = await filesFromDrop(drop([dirItem(tree)]));
    expect(out.files.map((f) => f.name)).toEqual(["a.epub", "b.epub"]);
    expect(out.unreadable).toBe(1);
  });

  it("uses the plain file list when the browser gives no items, and getAsFile when it gives no entries", async () => {
    const f = epub("x.epub", 1);
    expect((await filesFromDrop(drop([fileItem(f, null)]))).files).toEqual([f]);
    expect((await filesFromDrop({ items: [], files: [f] } as unknown as DataTransfer)).files).toEqual([f]);
  });

  it("ignores dragged items that are not files (text, links)", async () => {
    const f = epub("x.epub", 1);
    const dt = {
      items: [
        { kind: "string", webkitGetAsEntry: () => null, getAsFile: () => null },
        { kind: "file", webkitGetAsEntry: () => fileEntry(f), getAsFile: () => f },
      ],
      files: [f],
    } as unknown as DataTransfer;
    expect((await filesFromDrop(dt)).files).toEqual([f]);
  });
});
