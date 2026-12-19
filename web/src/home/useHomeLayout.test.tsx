// Layout storage (docs/widgets.md "Layout storage"): prefs key, version upgrades, localStorage first paint, debounced optimistic saves, other tabs' changes.
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { LAYOUT_KEY, useHomeLayout, type LayoutItem } from "./layout";
import { keys } from "../api/keys";
import { apiError, deferred, json, noAnswer, sent, serve } from "../test/http";
import { renderHookWithQuery } from "../test/render";

const PREF = `/api/prefs/${LAYOUT_KEY}`;
const LOCAL = "bookserver:web.home.layout";

function stored(value: unknown) {
  return { key: LAYOUT_KEY, value, updatedAt: "2026-12-17T10:00:00Z" };
}

/**
 * A clock that runs by itself (so waitFor works) and can jump ahead: install
 * it before rendering, then settle() lets well over the 300 ms save delay
 * pass, so a save that was going to happen has happened.
 */
function clock() {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  return { settle: () => act(() => vi.advanceTimersByTimeAsync(2000)) };
}

const v3 = (items: Partial<LayoutItem>[]) => ({ version: 3, items });

/** A server that keeps what it is sent, like the real prefs API. */
function prefsServer(initial: unknown | null) {
  let value = initial;
  serve((req) => {
    if (req.path !== PREF) return noAnswer(req);
    if (req.method === "GET") return value === null ? apiError(404, "not found") : json(stored(value));
    if (req.method === "PUT") {
      value = (req.body as { value: unknown }).value;
      return json(stored(value));
    }
    return noAnswer(req);
  });
  return {
    get value() {
      return value;
    },
    set value(v: unknown) {
      value = v;
    },
  };
}

describe("useHomeLayout", () => {
  it("shows the default board when nothing was ever saved, under the key web.home.layout", async () => {
    prefsServer(null);
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items).not.toBeNull());
    expect(LAYOUT_KEY).toBe("web.home.layout");
    expect(sent("GET", PREF)).toHaveLength(1);
    expect(result.current.items!.at(-1)!.type).toBe("library");
    expect(result.current.items!.map((i) => i.type)).toContain("nowreading");
  });

  it("shows a stored version 3 layout as it is and does not save it again", async () => {
    const t = clock();
    prefsServer(v3([
      { id: "a", type: "streak", w: 4, h: 4 },
      { id: "b", type: "hclist", w: 8, h: 4, opts: { source: "list:5" } },
    ]));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["a", "b"]));
    expect(result.current.items![1].opts).toEqual({ source: "list:5" });
    await t.settle();
    expect(sent("PUT", PREF)).toHaveLength(0);
  });

  it("replaces a version 1 layout by the default once and stores that as version 3", async () => {
    const srv = prefsServer({ version: 1, items: [{ id: "x", type: "recent", w: 6, h: 3 }] });
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.at(-1)?.type).toBe("library"));
    await waitFor(() => expect(sent("PUT", PREF)).toHaveLength(1));
    const saved = srv.value as { version: number; items: LayoutItem[] };
    expect(saved.version).toBe(3);
    expect(saved.items.map((i) => i.type)).toEqual(result.current.items!.map((i) => i.type));
    expect(saved.items.map((i) => i.id)).not.toContain("x");
  });

  it("upgrades a version 2 layout in place (sizes snapped, Up next becomes a Hardcover list) and saves it once", async () => {
    const t = clock();
    const srv = prefsServer({
      version: 2,
      items: [
        { id: "u", type: "upnext", w: 7, h: 3, opts: { listId: 42 } },
        { id: "r", type: "recent", w: 3, h: 5, opts: { max: 4 } },
      ],
    });
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["u", "r"]));
    expect(result.current.items).toEqual([
      { id: "u", type: "hclist", w: 8, h: 4, opts: { source: "list:42" } },
      { id: "r", type: "recent", w: 4, h: 4, opts: { max: 4 } },
    ]);
    await waitFor(() => expect(sent("PUT", PREF)).toHaveLength(1));
    expect(srv.value).toEqual({ version: 3, items: result.current.items });
    // Only once: the stored value is now current.
    await t.settle();
    expect(sent("PUT", PREF)).toHaveLength(1);
  });

  it("paints the copy from localStorage before the server answers", async () => {
    const local = v3([{ id: "l1", type: "goals", w: 4, h: 4 }]);
    localStorage.setItem(LOCAL, JSON.stringify(local));
    const answer = deferred<Response>();
    serve({ [`GET ${PREF}`]: () => answer.promise });
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["l1"]));
    // The server's copy wins once it arrives.
    answer.resolve(json(stored(v3([{ id: "s1", type: "streak", w: 8, h: 4 }]))));
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["s1"]));
  });

  it("falls back to the default board when the server cannot be reached and nothing is cached", async () => {
    serve({ [`GET ${PREF}`]: () => apiError(500, "down") });
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.length).toBeGreaterThan(0));
    expect(result.current.items!.at(-1)!.type).toBe("library");
  });

  it("debounces saves by 300 ms, sends only the latest layout, and updates the screen and localStorage at once", async () => {
    const srv = prefsServer(v3([{ id: "a", type: "goals", w: 4, h: 4 }]));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["a"]));

    vi.useFakeTimers();
    const one: LayoutItem[] = [{ id: "a", type: "goals", w: 8, h: 4, opts: {} }];
    const two: LayoutItem[] = [{ id: "a", type: "goals", w: 12, h: 4, opts: {} }];
    act(() => result.current.set(one, true));
    expect(result.current.items).toEqual(one); // optimistic
    await act(() => vi.advanceTimersByTimeAsync(200));
    act(() => result.current.set(two, true));
    expect(JSON.parse(localStorage.getItem(LOCAL)!)).toEqual({ version: 3, items: two });
    await act(() => vi.advanceTimersByTimeAsync(299));
    expect(sent("PUT", PREF)).toHaveLength(0);
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(sent("PUT", PREF)).toHaveLength(1);
    vi.useRealTimers();
    await waitFor(() => expect(srv.value).toEqual({ version: 3, items: two }));
    expect(sent("PUT", PREF)[0].body).toEqual({ value: { version: 3, items: two } });
  });

  it("takes over a change from another tab (prefs event), but not while local changes are unsaved", async () => {
    const srv = prefsServer(v3([{ id: "a", type: "goals", w: 4, h: 4 }]));
    const { result, qc } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["a"]));

    // Another tab saved; the event stream invalidates the pref.
    srv.value = v3([{ id: "b", type: "streak", w: 8, h: 4 }]);
    await act(() => qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) }));
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["b"]));

    // A local change that is not saved yet stays on screen.
    const mine: LayoutItem[] = [{ id: "mine", type: "recent", w: 8, h: 4, opts: {} }];
    act(() => result.current.set(mine));
    srv.value = v3([{ id: "c", type: "year", w: 4, h: 4 }]);
    await act(() => qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) }));
    await waitFor(() => expect(qc.getQueryData(keys.pref(LAYOUT_KEY))).toEqual(srv.value));
    await act(async () => {});
    expect(result.current.items).toEqual(mine);
  });

  it("sends a save that is still waiting right away when the page is left", async () => {
    prefsServer(v3([{ id: "a", type: "goals", w: 4, h: 4 }]));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["a"]));
    const next: LayoutItem[] = [{ id: "a", type: "goals", w: 8, h: 4, opts: {} }];
    act(() => result.current.set(next, true));
    expect(sent("PUT", PREF)).toHaveLength(0);
    window.dispatchEvent(new Event("pagehide"));
    expect(sent("PUT", PREF)).toHaveLength(1);
    await waitFor(() => expect(sent("PUT", PREF)[0].body).toEqual({ value: { version: 3, items: next } }));
  });
});

// BS-60: a save that fails is kept (on screen and as a draft that survives a
// reload), retried by itself, never silently replaced by another tab's
// layout, and saves go one at a time.
describe("saves that fail", () => {
  const DRAFT = LOCAL + ".draft";
  const A: LayoutItem[] = [{ id: "a", type: "goals", w: 4, h: 4, opts: {} }];
  const MINE: LayoutItem[] = [{ id: "a", type: "goals", w: 8, h: 4, opts: {} }];
  const OTHER: LayoutItem[] = [{ id: "o", type: "streak", w: 8, h: 4, opts: {} }];

  /** The prefs API, with a switch to make PUTs fail. */
  function flakyServer(initial: unknown) {
    let value = initial;
    const ctl = { down: false, value: () => value, set: (v: unknown) => (value = v) };
    serve((req) => {
      if (req.path !== PREF) return noAnswer(req);
      if (req.method === "GET") return json(stored(value));
      if (req.method === "PUT") {
        if (ctl.down) return apiError(503, "unavailable");
        value = (req.body as { value: unknown }).value;
        return json(stored(value));
      }
      return noAnswer(req);
    });
    return ctl;
  }

  async function ready(qcItems = ["a"]) {
    const view = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(view.result.current.items?.map((i) => i.id)).toEqual(qcItems));
    return view;
  }

  it("keeps the edit, says so, keeps a draft and retries by itself until it gets through", async () => {
    const srv = flakyServer(v3(A));
    const t = clock();
    const { result } = await ready();
    srv.down = true;
    act(() => result.current.set(MINE, true));
    await t.settle();
    await waitFor(() => expect(result.current.saveState).toBe("failed"));
    expect(result.current.items).toEqual(MINE);
    expect(JSON.parse(localStorage.getItem(DRAFT)!).items).toEqual(MINE);
    srv.down = false;
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    await waitFor(() => expect(result.current.saveState).toBe("saved"));
    expect(srv.value()).toEqual({ version: 3, items: MINE });
    expect(localStorage.getItem(DRAFT)).toBeNull();
  });

  it("tries again at once when the connection comes back", async () => {
    const srv = flakyServer(v3(A));
    const t = clock();
    const { result } = await ready();
    srv.down = true;
    act(() => result.current.set(MINE, true));
    await t.settle();
    await waitFor(() => expect(result.current.saveState).toBe("failed"));
    srv.down = false;
    const before = sent("PUT", PREF).length;
    act(() => window.dispatchEvent(new Event("online")));
    await waitFor(() => expect(result.current.saveState).toBe("saved"));
    expect(sent("PUT", PREF)).toHaveLength(before + 1);
  });

  it("asks instead of replacing it when another tab saves meanwhile; Keep this one saves it", async () => {
    const srv = flakyServer(v3(A));
    const t = clock();
    const { result, qc } = await ready();
    srv.down = true;
    act(() => result.current.set(MINE, true));
    await t.settle();
    srv.set(v3(OTHER));
    await act(() => qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) }));
    await waitFor(() => expect(result.current.saveState).toBe("conflict"));
    expect(result.current.items).toEqual(MINE);
    // No automatic retry over the other layout.
    srv.down = false;
    await act(() => vi.advanceTimersByTimeAsync(120_000));
    expect(srv.value()).toEqual(v3(OTHER));
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.saveState).toBe("saved"));
    expect(srv.value()).toEqual({ version: 3, items: MINE });
  });

  it("Use the other one drops the edit and its draft and shows the server's layout", async () => {
    const srv = flakyServer(v3(A));
    const t = clock();
    const { result, qc } = await ready();
    srv.down = true;
    act(() => result.current.set(MINE, true));
    await t.settle();
    srv.set(v3(OTHER));
    await act(() => qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) }));
    await waitFor(() => expect(result.current.saveState).toBe("conflict"));
    act(() => result.current.discard());
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["o"]));
    expect(result.current.saveState).toBe("saved");
    expect(localStorage.getItem(DRAFT)).toBeNull();
  });

  it("sends one save at a time and then the newest layout", async () => {
    const first = deferred<Response>();
    let value: unknown = v3(A);
    const bodies: unknown[] = [];
    serve((req) => {
      if (req.path !== PREF) return noAnswer(req);
      if (req.method === "GET") return json(stored(value));
      bodies.push((req.body as { value: unknown }).value);
      if (bodies.length === 1) return first.promise;
      value = (req.body as { value: unknown }).value;
      return json(stored(value));
    });
    const t = clock();
    const { result } = await ready();
    act(() => result.current.set(MINE, true));
    await t.settle();
    expect(bodies).toHaveLength(1);
    act(() => result.current.set(OTHER, true));
    await t.settle();
    expect(bodies).toHaveLength(1); // waits for the first answer
    first.resolve(json(stored(v3(MINE))));
    await waitFor(() => expect(bodies).toHaveLength(2));
    expect(bodies[1]).toEqual({ version: 3, items: OTHER });
    await waitFor(() => expect(value).toEqual({ version: 3, items: OTHER }));
  });

  it("after a reload, sends a draft again when the server still has what it was made from", async () => {
    const srv = flakyServer(v3(A));
    localStorage.setItem(LOCAL, JSON.stringify(v3(MINE)));
    localStorage.setItem(DRAFT, JSON.stringify({ items: MINE, base: A }));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(srv.value()).toEqual({ version: 3, items: MINE }));
    expect(result.current.items).toEqual(MINE);
    await waitFor(() => expect(localStorage.getItem(DRAFT)).toBeNull());
  });

  it("after a reload, asks when the server's layout changed since the draft was made", async () => {
    const srv = flakyServer(v3(OTHER));
    localStorage.setItem(LOCAL, JSON.stringify(v3(MINE)));
    localStorage.setItem(DRAFT, JSON.stringify({ items: MINE, base: A }));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(result.current.saveState).toBe("conflict"));
    expect(result.current.items).toEqual(MINE);
    expect(srv.value()).toEqual(v3(OTHER));
    expect(sent("PUT", PREF)).toHaveLength(0);
  });

  it("forgets a draft the server already has (the save sent while the page closed got through)", async () => {
    flakyServer(v3(MINE));
    localStorage.setItem(DRAFT, JSON.stringify({ items: MINE, base: A }));
    const { result } = renderHookWithQuery(() => useHomeLayout());
    await waitFor(() => expect(localStorage.getItem(DRAFT)).toBeNull());
    expect(result.current.saveState).toBe("saved");
    expect(sent("PUT", PREF)).toHaveLength(0);
  });

  it("a change put back before it was saved (a cancelled drag) leaves no unsaved state", async () => {
    const srv = flakyServer(v3(A));
    const { result, qc } = await ready();
    act(() => result.current.set(OTHER)); // live, while dragging
    act(() => result.current.set(A)); // cancelled: back to the start
    srv.set(v3([{ id: "b", type: "year", w: 4, h: 4 }]));
    await act(() => qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) }));
    await waitFor(() => expect(result.current.items?.map((i) => i.id)).toEqual(["b"]));
    expect(sent("PUT", PREF)).toHaveLength(0);
  });
});
