// BS-61: the shared modal dialog keeps the keyboard inside, makes the page
// behind it inert, closes on Escape and gives the focus back.
import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { Dialog } from "./overlay";
import { SearchBox } from "../search/SearchBox";
import { apiError, serve } from "../test/http";
import { renderAt } from "../test/render";

function Page({ alert = false }: { alert?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button onClick={() => setOpen(true)}>Open</button>
      <button>Behind</button>
      {open &&
        (alert ? (
          <Dialog title="Delete “Cosy”?" label="Delete shelf" role="alertdialog" onClose={() => setOpen(false)}>
            <button data-autofocus onClick={() => setOpen(false)}>Keep it</button>
            <button>Delete shelf</button>
          </Dialog>
        ) : (
          <Dialog title="New shelf" onClose={() => setOpen(false)}>
            <input aria-label="Name" />
            <button>Cancel</button>
            <button>Create shelf</button>
          </Dialog>
        ))}
    </>
  );
}

describe("Dialog", () => {
  it("takes the focus, keeps Tab inside, and gives the focus back on Escape", async () => {
    const user = userEvent.setup();
    render(<Page />);
    await user.click(screen.getByText("Open"));
    const dlg = screen.getByRole("dialog", { name: "New shelf" });
    expect(dlg).toHaveAttribute("aria-modal", "true");
    expect(screen.getByLabelText("Name")).toHaveFocus();
    await user.tab();
    await user.tab();
    expect(screen.getByText("Create shelf")).toHaveFocus();
    await user.tab(); // past the end: back to the first
    expect(screen.getByLabelText("Name")).toHaveFocus();
    await user.tab({ shift: true }); // before the start: the last
    expect(screen.getByText("Create shelf")).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByText("Open")).toHaveFocus();
  });

  it("makes the page behind it inert while open, and not after", async () => {
    const user = userEvent.setup();
    const { container } = render(<Page />);
    await user.click(screen.getByText("Open"));
    expect(container).toHaveAttribute("inert");
    expect(container).toHaveAttribute("aria-hidden", "true");
    await user.keyboard("{Escape}");
    expect(container).not.toHaveAttribute("inert");
    expect(container).not.toHaveAttribute("aria-hidden");
  });

  it("starts a destructive decision on the safe button", async () => {
    const user = userEvent.setup();
    render(<Page alert />);
    await user.click(screen.getByText("Open"));
    expect(screen.getByRole("alertdialog", { name: "Delete shelf" })).toBeInTheDocument();
    expect(screen.getByText("Keep it")).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(screen.getByText("Open")).toHaveFocus();
  });

  it("⌘K does not open the search behind it", async () => {
    serve({ "GET /api/prefs/web.home.layout": () => apiError(404, "not found") });
    const user = userEvent.setup();
    renderAt(
      <>
        <SearchBox />
        <Page />
      </>,
    );
    await user.click(screen.getByText("Open"));
    await user.keyboard("{Meta>}k{/Meta}");
    expect(screen.getByRole("combobox", { hidden: true })).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByLabelText("Name")).toHaveFocus();
  });
});
