// Fullscreen in the reader (owner, 2026-12-26): offered only where the browser
// can do it for a page (not Safari on the iPhone), with the webkit names of
// older iPads as well, and following the browser when it leaves by itself.
import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { canFullscreen, exitFullscreen, isFullscreen, useFullscreen } from "./fullscreen";

const set = (o: object, k: string, v: unknown) => Object.defineProperty(o, k, { value: v, configurable: true, writable: true });
const KEYS = ["fullscreenEnabled", "webkitFullscreenEnabled", "fullscreenElement", "webkitFullscreenElement", "exitFullscreen", "webkitExitFullscreen"];

afterEach(() => {
  for (const k of KEYS) delete (document as unknown as Record<string, unknown>)[k];
  for (const k of ["requestFullscreen", "webkitRequestFullscreen"]) delete (document.documentElement as unknown as Record<string, unknown>)[k];
});

it("is not offered where the browser cannot (Safari on the iPhone)", () => {
  set(document, "fullscreenEnabled", false);
  expect(canFullscreen()).toBe(false);
  const { result } = renderHook(() => useFullscreen());
  expect(result.current.can).toBe(false);
});

it("uses the webkit names where the standard ones are missing (older iPads)", async () => {
  set(document, "webkitFullscreenEnabled", true);
  expect(canFullscreen()).toBe(true);
  const request = vi.fn(() => {
    set(document, "webkitFullscreenElement", document.documentElement);
    document.dispatchEvent(new Event("webkitfullscreenchange"));
  });
  set(document.documentElement, "webkitRequestFullscreen", request);
  const exit = vi.fn(() => {
    set(document, "webkitFullscreenElement", null);
    document.dispatchEvent(new Event("webkitfullscreenchange"));
  });
  set(document, "webkitExitFullscreen", exit);

  const { result } = renderHook(() => useFullscreen());
  expect(result.current.on).toBe(false);
  await act(async () => result.current.toggle());
  expect(request).toHaveBeenCalledOnce();
  expect(result.current.on).toBe(true);
  await act(async () => result.current.toggle());
  expect(exit).toHaveBeenCalledOnce();
  expect(result.current.on).toBe(false);
});

it("follows the browser when fullscreen ends by Esc or the browser's own button", () => {
  set(document, "fullscreenEnabled", true);
  set(document, "fullscreenElement", document.documentElement);
  const { result } = renderHook(() => useFullscreen());
  expect(result.current.on).toBe(true);
  act(() => {
    set(document, "fullscreenElement", null);
    document.dispatchEvent(new Event("fullscreenchange"));
  });
  expect(result.current.on).toBe(false);
});

it("leaves only when it is fullscreen, and a refusal changes nothing", async () => {
  const exit = vi.fn(async () => {});
  set(document, "exitFullscreen", exit);
  await exitFullscreen();
  expect(exit).not.toHaveBeenCalled();

  set(document, "fullscreenEnabled", true);
  set(document.documentElement, "requestFullscreen", vi.fn(async () => Promise.reject(new TypeError("not allowed"))));
  const { result } = renderHook(() => useFullscreen());
  await act(async () => result.current.toggle());
  expect(isFullscreen()).toBe(false);
  expect(result.current.on).toBe(false);
});
