import { beforeEach, describe, expect, it } from "vitest";
import { charRange, firstWhere, toRange, toSpots } from "./text";

const spans = () => [...document.getElementsByClassName("koboSpan")];
const span = (id: string, text: string) => `<span class="koboSpan" id="${id}">${text}</span>`;
const text = (id: string) => document.getElementById(id)!.firstChild!;

beforeEach(() => {
  document.body.innerHTML = `<h1>Title</h1>\n<p id="p1">${span("kobo.1.1", "First one. ")}${span("kobo.1.2", "Grüße \u{1F680} go. ")}</p>\n<p id="p2">${span("kobo.2.1", "Some <i>slanted</i> words.")}</p>\n<p id="p3">after</p>`;
});

const select = (a: Node, i: number, b: Node, j: number) => {
  const r = document.createRange();
  r.setStart(a, i);
  r.setEnd(b, j);
  return toSpots(r, spans());
};

describe("toSpots", () => {
  it("counts letters inside a sentence, an emoji as two", () => {
    expect(select(text("kobo.1.2"), 2, text("kobo.1.2"), 8)).toEqual({ start: { span: "kobo.1.2", char: 2 }, end: { span: "kobo.1.2", char: 8 } });
  });

  it("counts across elements inside a sentence", () => {
    const i = document.querySelector("i")!.firstChild!;
    expect(select(i, 2, document.getElementById("kobo.2.1")!.lastChild!, 6)).toEqual({ start: { span: "kobo.2.1", char: 7 }, end: { span: "kobo.2.1", char: 18 } });
  });

  it("takes ends that lie outside of any sentence", () => {
    const [h1, p3] = [document.querySelector("h1")!, document.getElementById("p3")!];
    expect(select(h1.firstChild!, 2, p3.firstChild!, 3)).toEqual({ start: { span: "kobo.1.1", char: 0 }, end: { span: "kobo.2.1", char: 19 } });
    // From the end of one paragraph to the start of the next: a triple click.
    expect(select(document.getElementById("p1")!, 1, document.getElementById("p2")!, 0)).toEqual({ start: { span: "kobo.1.2", char: 0 }, end: { span: "kobo.1.2", char: 12 } });
  });

  it("leaves out the blanks at both ends, over a sentence's border too", () => {
    expect(select(text("kobo.1.1"), 10, text("kobo.1.2"), 6)).toEqual({ start: { span: "kobo.1.2", char: 0 }, end: { span: "kobo.1.2", char: 5 } });
    expect(select(text("kobo.1.1"), 5, text("kobo.1.2"), 0)).toEqual({ start: { span: "kobo.1.1", char: 6 }, end: { span: "kobo.1.1", char: 10 } });
  });

  it("is null without letters of a sentence", () => {
    expect(select(text("kobo.1.1"), 10, text("kobo.1.1"), 11)).toBeNull();
    expect(select(document.querySelector("h1")!.firstChild!, 0, document.querySelector("h1")!.firstChild!, 5)).toBeNull();
    expect(toSpots(document.createRange(), [])).toBeNull();
  });
});

describe("toRange", () => {
  it("is the way back from toSpots", () => {
    const spots = { start: { span: "kobo.1.2", char: 6 }, end: { span: "kobo.2.1", char: 12 } };
    const r = toRange(document, spots)!;
    expect(r.toString()).toBe("\u{1F680} go. \nSome slanted");
    expect(toSpots(r, spans())).toEqual(spots);
  });

  it("is null for places that are not there, are empty or run backwards", () => {
    const at = (span: string, char: number) => ({ span, char });
    expect(toRange(document, { start: at("kobo.9.1", 0), end: at("kobo.1.1", 2) })).toBeNull();
    expect(toRange(document, { start: at("kobo.1.1", 0), end: at("kobo.9.1", 2) })).toBeNull();
    expect(toRange(document, { start: at("kobo.1.1", 2), end: at("kobo.1.1", 2) })).toBeNull();
    expect(toRange(document, { start: at("kobo.2.1", 2), end: at("kobo.1.1", 2) })).toBeNull();
  });

  it("stops at the end of a sentence that is shorter than the place says", () => {
    expect(toRange(document, { start: { span: "kobo.1.1", char: 6 }, end: { span: "kobo.1.1", char: 99 } })!.toString()).toBe("one. ");
  });
});

it("charRange works on a text node as on an element", () => {
  expect(charRange(text("kobo.1.1"), 0, 5).toString()).toBe("First");
  expect(charRange(document.getElementById("kobo.2.1")!, 4, 8).toString()).toBe(" sla");
});

it("firstWhere finds the first of any position, also none", () => {
  for (let n = 0; n < 9; n++) for (let k = 0; k <= n; k++) expect(firstWhere(n, (i) => i >= k)).toBe(k);
});
