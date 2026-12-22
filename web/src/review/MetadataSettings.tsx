// Which details of a linked book come from Hardcover: a small popover on the
// review page, and a note on the book page to switch one book back to its
// file's details. The server applies the choices; nothing is worked out here.
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import type { Book } from "../api/client";
import {
  useMetadataSettings,
  useSetMetadataSettings,
  useSetMetadataSource,
  type MetadataFieldMode,
  type MetadataSettings,
} from "../api/review";

const FIELDS: { key: keyof MetadataSettings; label: string }[] = [
  { key: "title", label: "Title" },
  { key: "subtitle", label: "Subtitle" },
  { key: "authors", label: "Authors" },
  { key: "series", label: "Series" },
  { key: "cover", label: "Cover" },
  { key: "description", label: "Description" },
  { key: "pages", label: "Page count" },
  { key: "published", label: "Year" },
];

const MODES: { key: MetadataFieldMode; label: string; hint: string }[] = [
  { key: "replace", label: "Hardcover", hint: "Hardcover's when it has one" },
  { key: "fill", label: "If missing", hint: "Hardcover's only when the file has none" },
  { key: "off", label: "File", hint: "Always the file's own" },
];

export function MetadataSettingsButton() {
  // ?metadata=1 (a link from search) opens it, also when this page is already
  // shown. The mark then leaves the address, so Back and reload do not open it
  // again; the hash stays, it says which setting to point at.
  const [open, setOpen] = useState(false);
  const loc = useLocation();
  const nav = useNavigate();
  useEffect(() => {
    const sp = new URLSearchParams(loc.search);
    if (!sp.has("metadata")) return;
    setOpen(true);
    sp.delete("metadata");
    void nav({ search: sp.toString(), hash: loc.hash }, { replace: true });
  }, [loc.search]);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent | KeyboardEvent) => {
      if (e instanceof KeyboardEvent ? e.key === "Escape" : !ref.current?.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener("pointerdown", close);
    window.addEventListener("keydown", close);
    return () => {
      window.removeEventListener("pointerdown", close);
      window.removeEventListener("keydown", close);
    };
  }, [open]);
  return (
    <div className="rv-set" ref={ref}>
      <button type="button" className="lib-sel rv-set-btn" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        Details from Hardcover
      </button>
      {open && <SettingsPanel />}
    </div>
  );
}

function SettingsPanel() {
  const { data } = useMetadataSettings();
  const save = useSetMetadataSettings();
  return (
    <div className="rv-pop" role="dialog" aria-label="Details from Hardcover">
      <p>
        When a book is linked to Hardcover, where each detail comes from. The book file itself never changes, and
        changes apply to every linked book.
      </p>
      {data ? (
        <table>
          <tbody>
            {FIELDS.map((f) => (
              <tr key={f.key} id={`setting-hardcoverMetadata.${f.key}`}>
                <th>{f.label}</th>
                <td>
                  <div className="seg" role="radiogroup" aria-label={f.label}>
                    {MODES.map((m) => (
                      <button
                        key={m.key}
                        type="button"
                        role="radio"
                        aria-checked={data[f.key] === m.key}
                        className={data[f.key] === m.key ? "on" : ""}
                        title={m.hint}
                        onClick={() => save.mutate({ ...data, [f.key]: m.key })}
                      >
                        {m.label}
                      </button>
                    ))}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <div className="rv-row sk" />
      )}
    </div>
  );
}

/** On the book page: where its details come from, and a switch. */
export function MetadataSourceNote({ b }: { b: Book }) {
  const set = useSetMetadataSource(b.id);
  if (!b.metadataSource || (b.metadataSource === "file" && !b.hardcoverId)) return null;
  return (
    <p className="md-note">
      {b.metadataSource === "hardcover" ? (
        <>
          Details from Hardcover.{" "}
          <button type="button" className="lnk" onClick={() => set.mutate("file")}>
            Use the file’s details
          </button>
        </>
      ) : (
        <>
          Details from the book file.{" "}
          <button type="button" className="lnk" onClick={() => set.mutate("hardcover")}>
            Use Hardcover’s
          </button>
        </>
      )}
    </p>
  );
}
