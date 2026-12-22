// A search field kept in the address: a slow echo of our own typing never
// changes the field, an address changed from outside always does.
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useTypedText } from "./useAddressText";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

/** The address changes only when the test says so, as late as it likes. */
function field(start = "") {
  const writes: string[] = [];
  const ids = new Map<string, number>(); // the number each text was last written with
  const write = (v: string, id: number) => void (writes.push(v), ids.set(v, id));
  const h = renderHook(({ address, echo }) => useTypedText(address, echo, write, 150), {
    initialProps: { address: start, echo: undefined as number | undefined },
  });
  return {
    writes,
    text: () => h.result.current[0],
    type: (t: string) => act(() => h.result.current[1](t)),
    wait: (ms = 150) => act(() => void vi.advanceTimersByTime(ms)),
    /** The address shows this text: our own write of it, if there was one. */
    address: (address: string) => h.rerender({ address, echo: ids.get(address) }),
    /** The same, but not by our write: Back, or a link. */
    outside: (address: string) => h.rerender({ address, echo: undefined }),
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

it("follows Back to a text whose write the address never showed", () => {
  const f = field();
  f.type("sea");
  f.wait();
  f.type("");
  f.wait();
  f.address(""); // both writes at once: the address is where it started
  f.outside("sea");
  expect(f.text()).toBe("sea");
});

it("takes a link to a text that is just being written, too", () => {
  const f = field();
  f.type("sea");
  f.wait();
  f.type("seas");
  f.outside("sea");
  f.wait();
  expect(f.text()).toBe("sea");
  expect(f.writes).toEqual(["sea"]);
});

it("keeps what is being typed when another part of the address changes", () => {
  const f = field("sea");
  f.type("seas");
  f.outside("sea");
  f.wait();
  expect(f.text()).toBe("seas");
  expect(f.writes).toEqual(["seas"]);
});
