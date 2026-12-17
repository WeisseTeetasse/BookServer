// "#setting-<key>" links from search scroll the setting into view and mark it for a moment, once the page has drawn it (up to ~3 s).
import { useState } from "react";
import { act, render } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useSettingFocus } from "./focus";

function Page({ show, id = "setting-kobo.storeProxy" }: { show: boolean; id?: string }) {
  useSettingFocus();
  return show ? <div id={id}>Store proxy</div> : <p>loading</p>;
}

function mount(url: string) {
  let setShow: (v: boolean) => void = () => {};
  const router = createMemoryRouter([{ path: "*", element: <Holder /> }], { initialEntries: [url] });
  function Holder() {
    const [show, set] = useState(false);
    setShow = set;
    return <Page show={show} />;
  }
  render(<RouterProvider router={router} />);
  return { show: () => act(() => setShow(true)), router };
}

const el = () => document.getElementById("setting-kobo.storeProxy");
const frames = (n: number) => act(() => vi.advanceTimersByTime(n * 16));

let scrolled: ReturnType<typeof vi.spyOn>;
beforeEach(() => {
  vi.useFakeTimers();
  scrolled = vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(() => {});
});

describe("useSettingFocus", () => {
  it("waits for the setting to appear, scrolls it to the middle and marks it for a moment", () => {
    const m = mount("/settings/kobo#setting-kobo.storeProxy");
    frames(20);
    expect(scrolled).not.toHaveBeenCalled();
    m.show();
    frames(2);
    expect(scrolled).toHaveBeenCalledTimes(1);
    expect(scrolled.mock.contexts[0]).toBe(el());
    expect(scrolled.mock.calls[0][0]).toMatchObject({ block: "center" });
    expect(el()).toHaveClass("setting-flash");
    act(() => vi.advanceTimersByTime(2000));
    expect(el()).toHaveClass("setting-flash");
    act(() => vi.advanceTimersByTime(1000));
    expect(el()).not.toHaveClass("setting-flash");
  });

  it("gives up when the setting never shows within about 3 seconds", () => {
    const m = mount("/settings/kobo#setting-kobo.storeProxy");
    act(() => vi.advanceTimersByTime(5000));
    m.show();
    frames(10);
    expect(scrolled).not.toHaveBeenCalled();
    expect(el()).not.toHaveClass("setting-flash");
  });

  it("does nothing for other hashes", () => {
    const m = mount("/settings/kobo#devices");
    m.show();
    frames(10);
    expect(scrolled).not.toHaveBeenCalled();
  });

  it("decodes the key from the address", () => {
    const router = createMemoryRouter([{ path: "*", element: <Page show id="setting-a b" /> }], {
      initialEntries: ["/log#setting-a%20b"],
    });
    render(<RouterProvider router={router} />);
    frames(2);
    expect(document.getElementById("setting-a b")).toHaveClass("setting-flash");
  });

  it("runs again when a later link points at another setting", async () => {
    const router = createMemoryRouter([{ path: "*", element: <Page show /> }], { initialEntries: ["/settings/kobo"] });
    render(<RouterProvider router={router} />);
    frames(5);
    expect(scrolled).not.toHaveBeenCalled();
    await act(() => router.navigate("/settings/kobo#setting-kobo.storeProxy"));
    frames(2);
    expect(scrolled).toHaveBeenCalledTimes(1);
  });
});
