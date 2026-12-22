// A search field kept in the address: a slow echo of our own typing never
// changes the field, an address changed from outside always does.
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useAddressText } from "./useAddressText";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

/** The address changes only when the test says so, as late as it likes. */
function field(start = "") {
  const writes: string[] = [];
  const h = renderHook(({ address }) => useAddressText(address, (v) => writes.push(v), 150), { initialProps: { address: start } });
  return {
    writes,
    text: () => h.result.current[0],
    type: (t: string) => act(() => h.result.current[1](t)),
    wait: (ms = 150) => act(() => void vi.advanceTimersByTime(ms)),
    address: (address: string) => h.rerender({ address }),
  };
}

it("keeps a letter typed before the address shows the earlier ones", () => {
  const f = field();
  f.type("h");
  f.wait();
  f.type("ha");
  f.address("h");
  expect(f.text()).toBe("ha");
  f.wait();
  f.address("ha");
  expect(f.text()).toBe("ha");
  expect(f.writes).toEqual(["h", "ha"]);
});

it("writes a text taken back before the address showed the newer one", () => {
  const f = field("a");
  f.type("ab");
  f.wait();
  f.type("a");
  f.address("ab");
  f.wait();
  expect(f.writes).toEqual(["ab", "a"]);
  f.address("a");
  expect(f.text()).toBe("a");
});

it("takes over an address changed from outside, also one it wrote itself before", () => {
  const f = field();
  f.type("sea");
  f.wait();
  f.address("sea");
  f.address("");
  expect(f.text()).toBe("");
  f.address("sea");
  expect(f.text()).toBe("sea");
  f.wait();
  expect(f.writes).toEqual(["sea"]);
});

it("drops what was typed when the address changes from outside while it waits", () => {
  const f = field("old");
  f.type("older");
  f.address("");
  f.wait();
  expect(f.text()).toBe("");
  expect(f.writes).toEqual([]);
});

it("does not write spaces at the ends, nor take them out of the field", () => {
  const f = field();
  f.type("salt ");
  f.wait();
  f.address("salt");
  expect(f.text()).toBe("salt ");
  expect(f.writes).toEqual(["salt"]);
});
