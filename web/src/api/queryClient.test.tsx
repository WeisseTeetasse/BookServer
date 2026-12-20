// The app-wide message for changes that failed: shown once, never swallowed,
// with Try again where that can help.
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { Failures } from "../components/Failures";
import { Dialog } from "../library/overlay";
import { useFailures } from "../state/failures";
import { apiError, deferred, json, sent, serve } from "../test/http";
import { renderAt } from "../test/render";
import { useAddKobo } from "./kobo";
import { ApiError, api, unwrap } from "./client";
import { useShownHere } from "./queryClient";

const path = "/api/kobo/devices";
const device = { id: 1, name: "Libra", apiEndpoints: [], bookCount: 0, createdAt: "2026-12-01T10:00:00Z" };

function Add() {
  const add = useAddKobo();
  return <button onClick={() => add.mutate("Libra")}>add</button>;
}

describe("a failed change", () => {
  it("is shown with the server's words; Try again repeats it and the message goes", async () => {
    let n = 0;
    serve({ [`POST ${path}`]: () => (++n === 1 ? apiError(500, "database is locked") : json(device, 201)) });
    renderAt(<><Add /><Failures /></>);
    fireEvent.click(screen.getByText("add"));
    expect(await screen.findByRole("alert")).toHaveTextContent("The Kobo was not addedDatabase is locked.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(screen.queryByRole("alert")).toBeNull();
    await waitFor(() => expect(sent("POST", path).map((r) => r.body)).toEqual([{ name: "Libra" }, { name: "Libra" }]));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says in plain words that there was no answer", async () => {
    serve({ [`POST ${path}`]: () => Promise.reject(new TypeError("Load failed")) });
    renderAt(<><Add /><Failures /></>);
    fireEvent.click(screen.getByText("add"));
    expect(await screen.findByRole("alert")).toHaveTextContent("The server did not answer.");
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("offers no Try again for a refusal, and can be dismissed", async () => {
    serve({ [`POST ${path}`]: () => apiError(400, "name is too long") });
    renderAt(<><Add /><Failures /></>);
    fireEvent.click(screen.getByText("add"));
    await screen.findByText("Name is too long.");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("is said once however often it fails, and goes when it works after all", async () => {
    let ok = false;
    serve({ [`POST ${path}`]: () => (ok ? json(device, 201) : apiError(500, "busy")) });
    renderAt(<><Add /><Failures /></>);
    fireEvent.click(screen.getByText("add"));
    await screen.findByRole("alert");
    fireEvent.click(screen.getByText("add"));
    await waitFor(() => expect(sent("POST", path)).toHaveLength(2));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    ok = true;
    fireEvent.click(screen.getByText("add"));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("is left to the component that shows it, until that is gone", async () => {
    let answer = deferred<Response>();
    serve({ [`POST ${path}`]: () => answer.promise });
    function Inline() {
      const m = useMutation({
        meta: { failed: "Not added", inline: useShownHere() },
        mutationFn: async () => unwrap(await api.POST("/kobo/devices", { body: { name: "Libra" } })),
      });
      return <button onClick={() => m.mutate()}>{m.isError ? "failed here" : "add inline"}</button>;
    }
    let hide!: () => void;
    function Page() {
      const [on, setOn] = useState(true);
      hide = () => setOn(false);
      return <>{on && <Inline />}<Failures /></>;
    }
    renderAt(<Page />);
    fireEvent.click(screen.getByText("add inline"));
    answer.resolve(apiError(500, "busy"));
    fireEvent.click(await screen.findByText("failed here"));
    expect(screen.queryByRole("alert")).toBeNull();
    await waitFor(() => expect(sent("POST", path)).toHaveLength(2));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    answer = deferred<Response>();
    fireEvent.click(screen.getByRole("button"));
    await waitFor(() => expect(sent("POST", path)).toHaveLength(3));
    act(() => hide());
    answer.resolve(apiError(500, "busy"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Not added");
  });

  it("stays usable while a dialog makes the page inert", () => {
    renderAt(<><Failures /><Dialog title="Open" onClose={() => {}}>text</Dialog></>);
    act(() => useFailures.getState().report({ title: "Not saved", text: "busy" }));
    expect(screen.getByRole("alert").closest("[inert]")).toBeNull();
  });

  it("ApiError carries the status", async () => {
    serve({ [`POST ${path}`]: () => apiError(409, "taken") });
    const e = await api.POST("/kobo/devices", { body: { name: "x" } }).then(unwrap).catch((x) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect([e.status, e.message]).toEqual([409, "taken"]);
  });
});

it("every change the app can make says what failed", () => {
  const files = import.meta.glob("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true }) as Record<string, string>;
  const silent: string[] = [];
  let seen = 0;
  for (const [file, text] of Object.entries(files)) {
    if (/\.test\.tsx?$/.test(file)) continue;
    for (const part of text.split("useMutation({").slice(1)) {
      seen++;
      if (!/^[^]{0,200}?meta: \{\s*failed:/.test(part)) silent.push(`${file}: ${part.slice(0, 60)}`);
    }
  }
  expect(seen).toBeGreaterThan(25);
  expect(silent).toEqual([]);
});
