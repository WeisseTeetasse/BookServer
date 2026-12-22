package highlights

// Imported highlights and the Kobo cloud's complete sets (pass-4 review, finding 5),
// and highlights deleted on the Kobo but restored here (finding 4).

import (
	"context"
	"testing"
	"time"
)

// updatedAt reads when an annotation was last changed here.
func (e *hlEnv) updatedAt(t *testing.T, koboID string) time.Time {
	t.Helper()
	var u time.Time
	if err := e.st.R.QueryRow(`SELECT updated_at FROM annotations WHERE kobo_id = ?`, koboID).Scan(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

func (e *hlEnv) importOne(t *testing.T, a kann) {
	t.Helper()
	if n, err := e.s.ImportFromKobo(context.Background(), 1, raws(a), map[string]time.Time{}); err != nil || n != 1 {
		t.Fatalf("import: %d %v", n, err)
	}
	if r := e.mustRow(t, a.id); r.Device.Valid {
		t.Fatalf("an import has a device: %+v", r)
	}
}

func (e *hlEnv) replace(t *testing.T, want int, as ...kann) {
	t.Helper()
	if n, err := e.s.ReplaceFromKobo(context.Background(), 1, 1, raws(as...)); err != nil || n != want {
		t.Fatalf("ReplaceFromKobo = %d, %v; want %d changes", n, err, want)
	}
}

// An imported highlight the cloud reports unchanged counts as synced from then on, silently: no change counted, no event, same content and updated_at. Missing from a later complete set, it goes to the trash.
func TestSameCopyMarksImportSynced(t *testing.T) {
	e := hlSetup(t)
	imp := kann{id: "imp", typ: "note", text: "imported", note: strp("n"), mod: mod1}
	other := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	e.importOne(t, imp)
	e.replace(t, 1, other) // the cloud does not have the import yet
	before, updated, events := e.mustRow(t, "imp"), e.updatedAt(t, "imp"), len(e.changes())
	if before.DeletedAt.Valid || before.Device.Valid {
		t.Fatalf("import before the cloud had it: %+v", before)
	}

	// The same revision, with other words to show that content is not taken.
	same := imp
	same.text = "not a newer copy"
	for range 2 { // a repeated set changes nothing more
		e.replace(t, 0, same, other)
		r := e.mustRow(t, "imp")
		if r.Device.Int64 != 1 {
			t.Fatalf("not marked as synced: %+v", r)
		}
		r.Device = before.Device
		if r != before {
			t.Errorf("row changed:\n got %+v\nwant %+v", r, before)
		}
		if u := e.updatedAt(t, "imp"); !u.Equal(updated) {
			t.Errorf("updated_at moved from %v to %v", updated, u)
		}
	}
	if got := len(e.changes()); got != events {
		t.Errorf("%d change events for nothing new", got-events)
	}

	e.replace(t, 1, other)
	if r := e.mustRow(t, "imp"); r.DeletedBy.String != "kobo" || !r.DeletedAt.Valid {
		t.Errorf("gone from the cloud, but not in the trash: %+v", r)
	}
	if got := len(e.changes()); got != events+1 {
		t.Errorf("%d change events for the deletion, want 1", got-events)
	}

	// It comes back when the cloud has it again.
	e.replace(t, 1, imp, other)
	if r := e.mustRow(t, "imp"); r.DeletedAt.Valid || r.DeletedBy.Valid {
		t.Errorf("back in the cloud, but still in the trash: %+v", r)
	}
}

// A highlight that already has its Kobo keeps it when another Kobo reports the same copy.
func TestSameCopyKeepsItsKobo(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	if _, err := e.st.W.Exec(`INSERT INTO kobo_devices (id, token, name, created_at) VALUES (2, 'tok2', 'Clara', ?)`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(a)); err != nil {
		t.Fatal(err)
	}
	before, updated, events := e.mustRow(t, "k1"), e.updatedAt(t, "k1"), len(e.changes())
	if n, err := e.s.ReplaceFromKobo(ctx, 2, 1, raws(a)); err != nil || n != 0 {
		t.Fatalf("same copy from another Kobo: %d %v", n, err)
	}
	if r := e.mustRow(t, "k1"); r != before || r.Device.Int64 != 1 {
		t.Errorf("row changed:\n got %+v\nwant %+v", r, before)
	}
	if u := e.updatedAt(t, "k1"); !u.Equal(updated) || len(e.changes()) != events {
		t.Errorf("updated_at %v -> %v, %d events", updated, u, len(e.changes())-events)
	}
}

// An older copy from the cloud never overwrites a newer import.
func TestOlderCopyKeepsImport(t *testing.T) {
	e := hlSetup(t)
	imp := kann{id: "imp", typ: "note", text: "newer", note: strp("n"), mod: mod2}
	e.importOne(t, imp)
	before, events := e.mustRow(t, "imp"), len(e.changes())
	old := imp
	old.text, old.mod = "older", mod1
	e.replace(t, 0, old)
	r := e.mustRow(t, "imp")
	r.Device = before.Device // whether an older copy counts as synced is not this test's matter
	if r != before {
		t.Errorf("older copy changed the row:\n got %+v\nwant %+v", r, before)
	}
	if len(e.changes()) != events {
		t.Errorf("change event for an older copy")
	}
}

// An import deleted here stays in the trash as it is when the cloud reports the same copy, and when the cloud no longer has it.
func TestSameCopyKeepsLocalTrash(t *testing.T) {
	e := hlSetup(t)
	imp := kann{id: "imp", typ: "highlight", text: "imported", mod: mod1}
	other := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	e.importOne(t, imp)
	if err := e.s.Delete(context.Background(), e.mustRow(t, "imp").ID); err != nil {
		t.Fatal(err)
	}
	before, updated := e.mustRow(t, "imp"), e.updatedAt(t, "imp")
	if before.DeletedBy.String != "user" {
		t.Fatalf("not deleted here: %+v", before)
	}
	check := func(step string) {
		t.Helper()
		r := e.mustRow(t, "imp")
		r.Device = before.Device
		if r != before || !e.updatedAt(t, "imp").Equal(updated) {
			t.Errorf("%s changed the trashed row:\n got %+v\nwant %+v", step, r, before)
		}
	}
	e.replace(t, 1, imp, other) // only k1 is new
	check("the same copy")
	e.replace(t, 0, other)
	check("a set without it")
}

// Even a synced import survives an empty set: that is a reset Kobo or a book the cloud does not know, not a deletion.
func TestEmptySetKeepsSyncedImport(t *testing.T) {
	e := hlSetup(t)
	imp := kann{id: "imp", typ: "highlight", text: "imported", mod: mod1}
	e.importOne(t, imp)
	e.replace(t, 0, imp)
	if r := e.mustRow(t, "imp"); !r.Device.Valid {
		t.Fatalf("not marked as synced: %+v", r)
	}
	e.replace(t, 0)
	if r := e.mustRow(t, "imp"); r.DeletedAt.Valid {
		t.Errorf("trashed by an empty set: %+v", r)
	}
}

// An import the cloud never reports stays through any number of complete sets, also after the same file is imported again (an import is no sign of the cloud).
func TestImportNeverSeenStays(t *testing.T) {
	e := hlSetup(t)
	imp := kann{id: "imp", typ: "highlight", text: "imported", mod: mod1}
	a := kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	b := kann{id: "k2", typ: "highlight", text: "two", mod: mod1}
	e.importOne(t, imp)
	e.replace(t, 2, a, b)
	if n, err := e.s.ImportFromKobo(context.Background(), 1, raws(imp), map[string]time.Time{}); err != nil || n != 0 {
		t.Fatalf("second import: %d %v", n, err)
	}
	e.replace(t, 1, a) // k2 goes
	e.replace(t, 0, a)
	if r := e.mustRow(t, "imp"); r.DeletedAt.Valid || r.Device.Valid {
		t.Errorf("import the cloud never had: %+v", r)
	}
	if r := e.mustRow(t, "k2"); r.DeletedBy.String != "kobo" {
		t.Errorf("k2 not trashed: %+v", r)
	}
}

func (e *hlEnv) restoredMark(t *testing.T, koboID string) bool {
	t.Helper()
	var b bool
	if err := e.st.R.QueryRow(`SELECT restored FROM annotations WHERE kobo_id = ?`, koboID).Scan(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

// restoredSetup: k1 and k2 were synced, k2 is gone from the cloud and was restored here.
func restoredSetup(t *testing.T) (e *hlEnv, k1, k2 kann) {
	t.Helper()
	e = hlSetup(t)
	k1 = kann{id: "k1", typ: "highlight", text: "one", mod: mod1}
	k2 = kann{id: "k2", typ: "highlight", text: "two", mod: mod1}
	e.replace(t, 2, k1, k2)
	e.replace(t, 1, k1)
	r := e.mustRow(t, "k2")
	if r.DeletedBy.String != "kobo" {
		t.Fatalf("k2 not deleted: %+v", r)
	}
	if h, err := e.s.Restore(context.Background(), r.ID); err != nil || h.DeletedAt != nil {
		t.Fatalf("restore: %+v %v", h, err)
	}
	if !e.restoredMark(t, "k2") || e.restoredMark(t, "k1") {
		t.Fatalf("marks: k1 %v, k2 %v; want only k2", e.restoredMark(t, "k1"), e.restoredMark(t, "k2"))
	}
	return e, k1, k2
}

func (e *hlEnv) wantTrashed(t *testing.T, step, koboID, by string) {
	t.Helper()
	r := e.mustRow(t, koboID)
	if r.DeletedBy.String != by || r.DeletedAt.Valid != (by != "") {
		t.Errorf("%s: %s deleted by %q (at %v), want %q", step, koboID, r.DeletedBy.String, r.DeletedAt, by)
	}
}

// A highlight deleted on the Kobo and restored here survives every later complete set without it, an empty one too, and the trash clean-up.
func TestRestoredStaysWithoutTheCloud(t *testing.T) {
	e, k1, _ := restoredSetup(t)
	events := len(e.changes())
	for range 3 {
		e.replace(t, 0, k1)
		e.wantTrashed(t, "set without it", "k2", "")
	}
	e.replace(t, 0)
	e.wantTrashed(t, "empty set", "k1", "")
	e.wantTrashed(t, "empty set", "k2", "")
	if got := len(e.changes()); got != events {
		t.Errorf("%d change events for nothing new", got-events)
	}
	if err := e.s.cleanTrash(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.wantTrashed(t, "clean-up", "k2", "")
	if !e.restoredMark(t, "k2") {
		t.Error("mark lost although the cloud never sent it again")
	}
}

// Once the cloud has a restored highlight again, in whichever copy, its absence from a later set is a deletion as usual.
func TestRestoredThenBackInTheCloud(t *testing.T) {
	for _, c := range []struct {
		name, mod string
		changes   int
	}{{"same copy", mod1, 0}, {"older copy", mod0, 0}, {"newer copy", mod2, 1}} {
		t.Run(c.name, func(t *testing.T) {
			e, k1, k2 := restoredSetup(t)
			k2.mod = c.mod
			e.replace(t, c.changes, k1, k2)
			e.wantTrashed(t, "back in the cloud", "k2", "")
			if e.restoredMark(t, "k2") {
				t.Error("still marked as restored")
			}
			e.replace(t, 1, k1)
			e.wantTrashed(t, "gone again", "k2", "kobo")
		})
	}
}

// A KoboReader.sqlite import is no sign of the cloud: the restored highlight stays protected.
func TestImportKeepsRestoredMark(t *testing.T) {
	e, k1, k2 := restoredSetup(t)
	k2.text, k2.mod = "two, edited", mod2
	if n, err := e.s.ImportFromKobo(context.Background(), 1, raws(k2), map[string]time.Time{}); err != nil || n != 1 {
		t.Fatalf("import: %d %v", n, err)
	}
	e.replace(t, 0, k1)
	e.wantTrashed(t, "set after an import", "k2", "")
}

// A Kobo that names a restored highlight as deleted wins, and the mark is gone; restoring it again protects it again.
func TestDeletedOnKoboAfterRestore(t *testing.T) {
	e, k1, _ := restoredSetup(t)
	ctx := context.Background()
	if n, err := e.s.DeletedOnKobo(ctx, 1, []string{"k2"}); err != nil || n != 1 {
		t.Fatalf("DeletedOnKobo: %d %v", n, err)
	}
	e.wantTrashed(t, "named as deleted", "k2", "kobo")
	if e.restoredMark(t, "k2") {
		t.Error("still marked as restored")
	}
	if _, err := e.s.Restore(ctx, e.mustRow(t, "k2").ID); err != nil {
		t.Fatal(err)
	}
	e.replace(t, 0, k1)
	e.wantTrashed(t, "restored again", "k2", "")
}

// Deleting and restoring here needs no mark: such a highlight follows the cloud as before. Doing so to a restored one keeps its protection.
func TestLocalRestoreNeedsNoMark(t *testing.T) {
	e, k1, _ := restoredSetup(t)
	ctx := context.Background()
	k3 := kann{id: "k3", typ: "highlight", text: "three", mod: mod1}
	e.replace(t, 1, k1, k3)
	for _, k := range []string{"k2", "k3"} {
		id := e.mustRow(t, k).ID
		if err := e.s.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
		e.wantTrashed(t, "deleted here", k, "user")
		if _, err := e.s.Restore(ctx, id); err != nil {
			t.Fatal(err)
		}
		e.wantTrashed(t, "restored here", k, "")
	}
	if e.restoredMark(t, "k3") {
		t.Error("a local restore set the mark")
	}
	e.replace(t, 1, k1)
	e.wantTrashed(t, "gone from the cloud", "k3", "kobo")
	e.wantTrashed(t, "still protected", "k2", "")
}

// A list an upload may have overtaken only adds: nothing missing is deleted,
// nothing a Kobo deleted comes back, and the newer copy still wins.
func TestMergeFromKobo(t *testing.T) {
	e := hlSetup(t)
	ctx := t.Context()
	a := func(id, text, mod string) kann { return kann{id: id, typ: "highlight", text: text, mod: mod} }
	newer := time.Now().UTC().Format(time.RFC3339)
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(a("fresh", "fresh", mod1), a("gone", "gone", mod1), a("edited", "new text", newer))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DeletedOnKobo(ctx, 1, []string{"gone"}); err != nil {
		t.Fatal(err)
	}
	n, err := e.s.MergeFromKobo(ctx, 1, 1, raws(a("gone", "gone", mod1), a("edited", "old text", mod1), a("cloud", "cloud", mod1)))
	if err != nil || n != 1 {
		t.Fatalf("MergeFromKobo = %d, %v; want 1 change", n, err)
	}
	if e.mustRow(t, "fresh").DeletedAt.Valid || e.mustRow(t, "cloud").DeletedAt.Valid {
		t.Error("a highlight went to the trash")
	}
	if !e.mustRow(t, "gone").DeletedAt.Valid {
		t.Error("a deleted highlight came back")
	}
	if got := e.mustRow(t, "edited").Text; got != "new text" {
		t.Errorf("text %q, want the newer one", got)
	}
}
