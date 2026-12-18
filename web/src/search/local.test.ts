// The UI's own search entries: same normalisation and 1 / .9 / .8 / .7 / .6 / 0 scale as the server's search.Score, settings links, `in:` / "quotes".
import { describe, expect, it } from "vitest";
import { ACTIONS, PAGES, normalize, score, scoreEntry, settingHref, textQuery } from "./local";
import type { SettingInfo } from "../api/search";

describe("normalize", () => {
  it("lower-cases, drops accents and turns everything but letters and digits into single spaces", () => {
    expect(normalize("Brontë, Charlotte")).toBe("bronte charlotte");
    expect(normalize("  Über--Größe!!  2nd ")).toBe("uber große 2nd");
    expect(normalize("...")).toBe("");
  });
});

describe("score", () => {
  const name = "Hardcover sync";
  it.each([
    ["the same name, ignoring case, accents and punctuation", "hardcover SYNC!", name, 1],
    ["the same name with accents", "bronte", "Brontë", 1],
    ["the name starts with it", "hard", name, 0.9],
    ["the name starts with it, across words", "hardcover s", name, 0.9],
    ["every word starts a word of the name, in order", "ha sy", name, 0.8],
    ["a later word of the name", "sync", name, 0.8],
    ["every word starts a word, in another order", "sync hard", name, 0.7],
    ["found inside a word", "cover", name, 0.6],
    ["no match", "kobo", name, 0],
    ["one word missing", "hard kobo", name, 0],
    ["empty query", "", name, 0],
    ["query of punctuation only", "?!", name, 0],
    ["empty name", "x", "", 0],
  ])("%s", (_what, q, n, want) => {
    expect(score(q, n)).toBe(want);
  });
});

describe("scoreEntry", () => {
  it("uses the label's full score when the label matches", () => {
    expect(scoreEntry("ho", "Home", ["dashboard"])).toBe(0.9);
    expect(scoreEntry("home", "Home", ["home page"])).toBe(1);
  });

  it("caps a match on other words at 0.55, below a label match", () => {
    expect(scoreEntry("dashboard", "Home", ["start", "dashboard"])).toBe(0.55);
    expect(scoreEntry("dash", "Home", ["dashboard"])).toBe(0.55);
    expect(scoreEntry("board", "Home", ["dashboard"])).toBe(0.55);
    expect(scoreEntry("zzz", "Home", ["dashboard"])).toBe(0);
    expect(scoreEntry("zzz", "Home")).toBe(0);
  });
});

describe("pages and commands", () => {
  it("lists every page once, with the settings, Jobs and Activity under /settings (old addresses only redirect)", () => {
    const ids = PAGES.map((p) => p.id);
    expect(new Set(ids).size).toBe(ids.length);
    const to = Object.fromEntries(PAGES.map((p) => [p.label, p.to]));
    expect(to.Kobo).toBe("/settings/kobo");
    expect(to["Hardcover sync"]).toBe("/settings/hardcover");
    expect(to.Jobs).toBe("/settings/jobs");
    expect(to.Activity).toBe("/settings/activity");
    for (const p of PAGES) expect(["/kobo", "/sync", "/jobs", "/activity", "/log", "/settings/log"], p.id).not.toContain(p.to);
  });

  it("finds a page by one of its other words", () => {
    const kobo = PAGES.find((p) => p.id === "kobo")!;
    expect(scoreEntry("ereader", kobo.label, kobo.keywords)).toBeGreaterThan(0);
    const upload = ACTIONS.find((a) => a.id === "upload")!;
    expect(scoreEntry("import", upload.label, upload.keywords)).toBeGreaterThan(0);
  });
});

describe("settingHref", () => {
  const s = (section: SettingInfo["section"], key: string): SettingInfo => ({
    key,
    section,
    sectionLabel: "x",
    label: "x",
    description: "x",
  });

  it("links to the page that shows the setting, with #setting-<key>", () => {
    expect(settingHref(s("kobo", "kobo.storeProxy"))).toBe("/settings/kobo#setting-kobo.storeProxy");
    expect(settingHref(s("hardcoverSync", "hardcoverSync.status"))).toBe("/settings/hardcover#setting-hardcoverSync.status");
    expect(settingHref(s("logs", "logs.level"))).toBe("/settings/activity#setting-logs.level");
    expect(settingHref(s("hardcoverMetadata", "hardcoverMetadata.title"))).toMatch(/#setting-hardcoverMetadata\.title$/);
  });
});

describe("textQuery (search inside the books)", () => {
  it("takes what follows in: as the text query", () => {
    expect(textQuery("in: dragons")).toBe("dragons");
    expect(textQuery("in:dragons and ships")).toBe("dragons and ships");
    expect(textQuery("  in:   sea  ")).toBe("sea");
  });

  it('keeps "quoted words" whole, as a phrase for the server', () => {
    expect(textQuery('"the grey sea"')).toBe('"the grey sea"');
    expect(textQuery('storm "the grey sea"')).toBe('storm "the grey sea"');
  });

  it("is null for an ordinary search by name", () => {
    expect(textQuery("dragons")).toBeNull();
    expect(textQuery("inside")).toBeNull();
    expect(textQuery("")).toBeNull();
  });
});
