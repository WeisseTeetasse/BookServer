import { useState } from "react";
import { useNavigate } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../api/client";
import { useDeleteBooks } from "../api/library";
import { Dialog } from "./overlay";
import { Icon } from "./icons";

/** Freeze the ids being confirmed even if a pending shift-click completes. */
export function DeleteBooks({ ids, onDeleted }: { ids: number[]; onDeleted?: () => void }) {
  const [picked, setPicked] = useState<number[]>();
  const nav = useNavigate();
  const close = () => setPicked(undefined);
  return (
    <>
      <button type="button" className={onDeleted ? "btn-soft btn-del" : "bp-lnk"} disabled={!ids.length}
        onClick={() => setPicked([...ids])}>
        <Icon name="trash" size={onDeleted ? 16 : 13} /> Delete
      </button>
      {picked && <DeleteBooksDialog ids={picked} close={close} done={() => {
        close();
        if (onDeleted) onDeleted();
        else if (window.history.state?.idx > 0) void nav(-1);
        else void nav("/library", { replace: true });
      }} />}
    </>
  );
}

function DeleteBooksDialog({ ids, close, done }: { ids: number[]; close: () => void; done: () => void }) {
  const del = useDeleteBooks();
  const preview = useQuery({
    queryKey: ["delete-preview", ids],
    queryFn: async () => unwrap(await api.POST("/books/delete-preview", { body: { bookIds: ids } })),
    gcTime: 0,
    staleTime: 0,
  });
  const what = ids.length === 1 ? "this book" : `these ${ids.length} books`;
  return (
    <Dialog role="alertdialog" title={`Delete ${what}?`} onClose={() => { if (!del.isPending) close(); }}>
      <p>Files, reading state, highlights and shelf memberships are permanently deleted. Kobo removes {ids.length === 1 ? "it" : "them"} on its next sync. Reading time stays in Stats.</p>
      {preview.isPending && <p>Checking these books…</p>}
      {preview.data && (
        <ul className="del-list" aria-label="Books to delete">
          {preview.data.books.map((b) => (
            <li key={b.id}><b>{b.title}</b>{b.authors.length > 0 && <small>{b.authors.join(", ")}</small>}</li>
          ))}
        </ul>
      )}
      {preview.isError && <p role="alert">Could not check these books. <button onClick={() => void preview.refetch()}>Retry</button></p>}
      {preview.data?.linked && <p>When the last linked copy goes, Hardcover removal is queued, including status, rating and dates. Lists and published quotes stay.</p>}
      {preview.data?.read && <p>Removing a read book from Hardcover also removes its read history and contribution to your yearly goal.</p>}
      {del.isError && <p role="alert">{del.error.message}</p>}
      <div className="dlg-actions">
        <button type="button" className="btn-ghost" data-autofocus disabled={del.isPending} onClick={close}>Cancel</button>
        <button type="button" className="btn-dark danger" disabled={!preview.isSuccess || preview.isFetching || del.isPending}
          onClick={() => del.mutate(ids, { onSuccess: done })}>{del.isPending ? "Deleting…" : "Delete permanently"}</button>
      </div>
    </Dialog>
  );
}
