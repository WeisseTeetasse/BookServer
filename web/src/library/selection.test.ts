// Multi-select in a cover grid: select mode on/off, toggling, picking or dropping many, stopping clears the pick.
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useSelection } from "./selection";

describe("useSelection", () => {
  it("starts outside select mode with nothing picked", () => {
    const { result } = renderHook(() => useSelection());
    expect(result.current.active).toBe(false);
    expect([...result.current.ids]).toEqual([]);
  });

  it("toggles single books on and off", () => {
    const { result } = renderHook(() => useSelection());
    act(() => result.current.start());
    act(() => result.current.toggle(3));
    act(() => result.current.toggle(5));
    expect([...result.current.ids].sort()).toEqual([3, 5]);
    act(() => result.current.toggle(3));
    expect([...result.current.ids]).toEqual([5]);
    expect(result.current.active).toBe(true);
  });

  it("picks or drops a list of books at once, without duplicates", () => {
    const { result } = renderHook(() => useSelection());
    act(() => result.current.set([1, 2, 3], true));
    act(() => result.current.set([2, 3, 4], true));
    expect([...result.current.ids].sort()).toEqual([1, 2, 3, 4]);
    act(() => result.current.set([1, 4, 99], false));
    expect([...result.current.ids].sort()).toEqual([2, 3]);
  });

  it("clear empties the pick but stays in select mode; stop leaves select mode and empties it", () => {
    const { result } = renderHook(() => useSelection());
    act(() => result.current.start());
    act(() => result.current.set([1, 2], true));
    act(() => result.current.clear());
    expect(result.current.ids.size).toBe(0);
    expect(result.current.active).toBe(true);
    act(() => result.current.set([7], true));
    act(() => result.current.stop());
    expect(result.current.ids.size).toBe(0);
    expect(result.current.active).toBe(false);
  });

  it("track tells a selection that was cleared or stopped meanwhile from the same one", () => {
    const { result } = renderHook(() => useSelection());
    act(() => result.current.start());
    const a = result.current.track();
    act(() => result.current.toggle(1));
    expect(a()).toBe(true);
    act(() => result.current.clear());
    expect(a()).toBe(false);
    const b = result.current.track();
    act(() => result.current.stop());
    act(() => result.current.start());
    expect(b()).toBe(false);
    expect(result.current.track()()).toBe(true);
  });

  it("never changes a pick the grid already holds (a new set each time)", () => {
    const { result } = renderHook(() => useSelection());
    act(() => result.current.set([1], true));
    const before = result.current.ids;
    act(() => result.current.toggle(2));
    expect([...before]).toEqual([1]);
    expect(result.current.ids).not.toBe(before);
  });
});
