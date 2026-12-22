import { describe, expect, it } from "vitest";
import { keyAction, swipeOf, tapZone } from "./input";

const press = (key: string, over: Partial<Parameters<typeof keyAction>[0]> = {}) =>
  keyAction({ key, shiftKey: false, metaKey: false, ctrlKey: false, altKey: false, defaultPrevented: false, target: null, ...over });

const element = (html: string) => {
  const div = document.createElement("div");
  div.innerHTML = html;
  return div.firstElementChild!;
};

describe("keys", () => {
  it.each([
    ["ArrowRight", "next"], ["PageDown", "next"], [" ", "next"],
    ["ArrowLeft", "prev"], ["PageUp", "prev"],
    ["Home", "home"], ["End", "end"], ["Escape", "escape"], ["a", null], ["ArrowDown", null],
  ])("%s means %s", (key, action) => {
    expect(press(key)).toBe(action);
  });

  it("goes back with shift and space", () => {
    expect(press(" ", { shiftKey: true })).toBe("prev");
  });

  it("leaves the browser its shortcuts", () => {
    for (const over of [{ metaKey: true }, { ctrlKey: true }, { altKey: true }, { defaultPrevented: true }])
      expect(press("ArrowLeft", over)).toBeNull();
  });

  it("leaves fields their keys, and buttons the space bar", () => {
    for (const html of ["<input>", "<textarea></textarea>", "<select></select>"])
      expect(press("ArrowRight", { target: element(html) })).toBeNull();
    expect(press("Escape", { target: element("<input>") })).toBe("escape");
    const button = element("<button><b>x</b></button>");
    expect(press(" ", { target: button.firstElementChild })).toBeNull();
    expect(press("ArrowRight", { target: button })).toBe("next");
  });
});

describe("taps and swipes", () => {
  it("turns at the outer quarters and shows the bars in the middle", () => {
    expect([0, 99, 100, 200, 300, 301, 400].map((x) => tapZone(x, 400))).toEqual(
      ["prev", "prev", "middle", "middle", "middle", "next", "next"],
    );
  });

  const from = { x: 200, y: 300, at: 0 };
  it("takes a quick sideways stroke as a turn", () => {
    expect(swipeOf(from, { x: 100, y: 320, at: 200 })).toBe(1);
    expect(swipeOf(from, { x: 300, y: 280, at: 200 })).toBe(-1);
  });

  it("does not take a short, slanted or slow one", () => {
    expect(swipeOf(from, { x: 160, y: 300, at: 200 })).toBeNull();
    expect(swipeOf(from, { x: 100, y: 370, at: 200 })).toBeNull();
    expect(swipeOf(from, { x: 100, y: 300, at: 900 })).toBeNull();
  });
});
