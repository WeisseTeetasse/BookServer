// Runs before every test file: DOM matchers, the fake network, and the few
// browser APIs jsdom does not have (as inert stand-ins, so components that
// only call them render; tests that care about one install their own fake).
import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach, beforeEach, vi } from "vitest";
import { useFailures } from "../state/failures";
import { checkUnmatched, resetHttp } from "./http";

class NoopObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

const g = globalThis as Record<string, unknown>;
g.ResizeObserver ??= NoopObserver;
g.IntersectionObserver ??= NoopObserver;
Range.prototype.getClientRects ??= () => [] as unknown as DOMRectList;
Element.prototype.scrollIntoView ??= function () {};
window.scrollTo = (() => {}) as typeof window.scrollTo;
window.matchMedia ??= ((query: string) => ({
  matches: false,
  media: query,
  onchange: null,
  addListener() {},
  removeListener() {},
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent: () => false,
})) as typeof window.matchMedia;

// The app's own stream is started in main.tsx, never by the units under test;
// a stand-in keeps an accidental `new EventSource` from throwing.
if (!("EventSource" in globalThis)) {
  g.EventSource = class {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    readyState = 0;
    addEventListener() {}
    removeEventListener() {}
    close() {
      this.readyState = 2;
    }
  };
}

beforeEach(() => {
  resetHttp();
  localStorage.clear();
  useFailures.setState({ list: [] });
});

afterEach(async () => {
  cleanup();
  vi.useRealTimers();
  await checkUnmatched();
});
