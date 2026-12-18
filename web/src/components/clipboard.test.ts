// copyText: the clipboard API where the page is a secure context, the old
// textarea + execCommand("copy") over plain http (the home network).
import { afterEach, describe, expect, it, vi } from "vitest";
import { copyText } from "./clipboard";

function setSecure(secure: boolean, writeText?: (t: string) => Promise<void>) {
  vi.stubGlobal("isSecureContext", secure);
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: writeText ? { writeText } : undefined });
}

afterEach(() => {
  vi.unstubAllGlobals();
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
  vi.restoreAllMocks();
});

describe("copyText", () => {
  it("over plain http copies through a selected textarea and cleans up after itself", async () => {
    setSecure(false);
    let selected = "";
    const exec = vi.fn((cmd: string) => {
      const ta = document.querySelector("textarea")!;
      selected = ta.value.slice(ta.selectionStart, ta.selectionEnd);
      return cmd === "copy";
    });
    document.execCommand = exec as unknown as typeof document.execCommand;
    expect(await copyText("api_endpoint=http://bookhost:8200/kobo/abc")).toBe(true);
    expect(exec).toHaveBeenCalledWith("copy");
    expect(selected).toBe("api_endpoint=http://bookhost:8200/kobo/abc");
    expect(document.querySelector("textarea")).toBeNull();
  });

  it("says so when the browser refuses to copy", async () => {
    setSecure(false);
    document.execCommand = (() => false) as unknown as typeof document.execCommand;
    expect(await copyText("x")).toBe(false);
    document.execCommand = (() => {
      throw new Error("not allowed");
    }) as unknown as typeof document.execCommand;
    expect(await copyText("x")).toBe(false);
  });

  it("uses the clipboard API in a secure context", async () => {
    const writeText = vi.fn(async () => {});
    setSecure(true, writeText);
    const exec = vi.fn(() => true);
    document.execCommand = exec as unknown as typeof document.execCommand;
    expect(await copyText("line")).toBe(true);
    expect(writeText).toHaveBeenCalledWith("line");
    expect(exec).not.toHaveBeenCalled();
  });

  it("falls back to the textarea when the clipboard API refuses", async () => {
    setSecure(true, async () => {
      throw new DOMException("denied", "NotAllowedError");
    });
    const exec = vi.fn(() => true);
    document.execCommand = exec as unknown as typeof document.execCommand;
    expect(await copyText("line")).toBe(true);
    expect(exec).toHaveBeenCalledWith("copy");
  });
});
