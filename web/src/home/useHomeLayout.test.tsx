// Layout storage (docs/widgets.md "Layout storage"): prefs key, version upgrades, localStorage first paint, debounced optimistic saves, other tabs' changes.
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { LAYOUT_KEY, useHomeLayout, type LayoutItem } from "./layout";
import { keys } from "../api/keys";
import { apiError, deferred, json, sent, serve } from "../test/http";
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
    if (req.path !== PREF) return apiError(599, "unexpected");
    if (req.method === "GET") return value === null ? apiError(404, "not found") : json(stored(value));
    if (req.method === "PUT") {
      value = (req.body as { value: unknown }).value;
      return json(stored(value));
    }
    return apiError(405);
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
