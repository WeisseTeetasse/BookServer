// Uploads store (state/uploads.ts): uploads still sending, keyed by id; put replaces, patch merges, remove drops.
import { beforeEach, describe, expect, it } from "vitest";
import { useUploads, type Upload } from "./uploads";

const up = (id: string, p: Partial<Upload> = {}): Upload => ({
  id,
  label: `${id}.epub`,
  files: 1,
  loaded: 0,
  total: 1000,
  state: "sending",
  startedAt: 1,
  ...p,
});

beforeEach(() => useUploads.setState({ uploads: [] }));

describe("useUploads", () => {
  it("adds uploads in the order they start", () => {
    const s = useUploads.getState();
    s.put(up("a"));
    s.put(up("b"));
    expect(useUploads.getState().uploads.map((u) => u.id)).toEqual(["a", "b"]);
  });

  it("replaces an upload put again under the same id instead of adding it twice", () => {
    const s = useUploads.getState();
    s.put(up("a"));
    s.put(up("b"));
    s.put(up("a", { label: "12 files", files: 12 }));
    const list = useUploads.getState().uploads;
    expect(list.filter((u) => u.id === "a")).toHaveLength(1);
    expect(list.find((u) => u.id === "a")).toMatchObject({ label: "12 files", files: 12 });
  });

  it("patches only the named upload and keeps its other fields", () => {
    const s = useUploads.getState();
    s.put(up("a"));
    s.put(up("b"));
    s.patch("a", { loaded: 400 });
    s.patch("a", { state: "sent", jobId: 9 });
    const [a, b] = useUploads.getState().uploads;
    expect(a).toEqual(up("a", { loaded: 400, state: "sent", jobId: 9 }));
    expect(b).toEqual(up("b"));
  });

  it("ignores a patch or remove for an unknown id", () => {
    const s = useUploads.getState();
    s.put(up("a"));
    s.patch("zzz", { loaded: 5 });
    s.remove("zzz");
    expect(useUploads.getState().uploads).toEqual([up("a")]);
  });

  it("removes an upload", () => {
    const s = useUploads.getState();
    s.put(up("a"));
    s.put(up("b"));
    s.remove("a");
    expect(useUploads.getState().uploads.map((u) => u.id)).toEqual(["b"]);
  });

  it("tells subscribers about every change, with a new list each time", () => {
    const seen: Upload[][] = [];
    const stop = useUploads.subscribe((st) => seen.push(st.uploads));
    const s = useUploads.getState();
    s.put(up("a"));
    s.patch("a", { loaded: 10 });
    stop();
    expect(seen).toHaveLength(2);
    expect(seen[0]).not.toBe(seen[1]);
    expect(seen[0][0].loaded).toBe(0); // the earlier list was not changed in place
  });
});
