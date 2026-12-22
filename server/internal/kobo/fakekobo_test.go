package kobo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// fakeKobo is a Kobo that syncs like a real one: it keeps the token of the
// last answer it got and what the answers brought. An answer can get lost on
// the way: then neither changes.
type fakeKobo struct {
	e    *env
	dev  Device
	tok  string
	hdr  []string            // extra request headers
	got  map[string]int      // how often each book arrived (new or changed), by uuid
	name map[string]string   // book uuid -> title
	done map[string]bool     // books that are Finished
	tags map[string][]string // collection name -> book uuids
	tagN map[string]string   // collection id -> name
}

func (e *env) kobo(name string) *fakeKobo {
	e.t.Helper()
	k := &fakeKobo{e: e, dev: e.device(name)}
	k.wipe()
	return k
}

// wipe empties the Kobo, token included, as signing out does.
func (k *fakeKobo) wipe() {
	k.tok = ""
	k.got, k.name, k.done = map[string]int{}, map[string]string{}, map[string]bool{}
	k.tags, k.tagN = map[string][]string{}, map[string]string{}
}

// lose asks for a sync round whose answer never arrives.
func (k *fakeKobo) lose() []map[string]any {
	k.e.t.Helper()
	entries, _, _ := k.e.sync(k.dev, k.tok, k.hdr...)
	return entries
}

// round syncs one round and takes the answer.
func (k *fakeKobo) round() (entries []map[string]any, more bool) {
	k.e.t.Helper()
	entries, k.tok, more = k.e.sync(k.dev, k.tok, k.hdr...)
	k.take(entries)
	return entries, more
}

// sync syncs until the server has nothing more.
func (k *fakeKobo) sync() (all []map[string]any) {
	k.e.t.Helper()
	for i := 0; ; i++ {
		entries, more := k.round()
		all = append(all, entries...)
		if !more {
			return all
		}
		if i == 20 {
			k.e.t.Fatal("sync never ends")
		}
	}
}

func (k *fakeKobo) take(entries []map[string]any) {
	k.e.t.Helper()
	for _, en := range entries {
		for kind, v := range en {
			switch kind {
			case "NewEntitlement", "ChangedEntitlement":
				id := fmt.Sprint(get(v, "BookEntitlement", "Id"))
				if get(v, "BookEntitlement", "IsRemoved") == true {
					delete(k.name, id)
					delete(k.done, id)
					continue
				}
				if _, known := k.name[id]; !known && kind == "ChangedEntitlement" {
					k.e.t.Errorf("the Kobo got a change to a book it does not have: %v", get(v, "BookMetadata", "Title"))
				}
				if kind == "ChangedEntitlement" {
					continue // a new file; a Kobo leaves the details as they are
				}
				k.got[id]++
				k.name[id] = fmt.Sprint(get(v, "BookMetadata", "Title"))
				if get(v, "ReadingState", "StatusInfo", "Status") == "Finished" {
					k.done[id] = true
				}
			case "ChangedProductMetadata":
				id := fmt.Sprint(get(v, "BookEntitlement", "Id"))
				if _, known := k.name[id]; !known {
					k.e.t.Errorf("the Kobo got new details of a book it does not have: %v", get(v, "BookMetadata", "Title"))
				}
				k.got[id]++
				k.name[id] = fmt.Sprint(get(v, "BookMetadata", "Title"))
			case "ChangedReadingState":
				k.done[fmt.Sprint(get(v, "ReadingState", "EntitlementId"))] = get(v, "ReadingState", "StatusInfo", "Status") == "Finished"
			case "NewTag", "ChangedTag":
				id, name := fmt.Sprint(get(v, "Tag", "Id")), fmt.Sprint(get(v, "Tag", "Name"))
				if old, known := k.tagN[id]; known {
					delete(k.tags, old)
				} else if kind == "ChangedTag" {
					k.e.t.Errorf("the Kobo got a change to a collection it does not have: %s", name)
				}
				k.tagN[id], k.tags[name] = name, tagItems(v.(map[string]any))
				for _, u := range k.tags[name] {
					if _, ok := k.name[u]; !ok {
						k.e.t.Errorf("collection %q names a book the Kobo does not have: %s", name, u)
					}
				}
			case "DeletedTag":
				id := fmt.Sprint(get(v, "Tag", "Id"))
				delete(k.tags, k.tagN[id])
				delete(k.tagN, id)
			}
		}
	}
}

// report sends the Kobo's reading state for a book.
func (k *fakeKobo) report(b seeded, status, at string, pct float64) {
	k.e.t.Helper()
	putState(k.e.t, k.e, k.dev, b.UUID, stateBody(b, status, at, pct))
}

// inStep checks that the Kobo has exactly the library: every book under its
// title, read ones Finished, and the collections of the manual shelves.
func (k *fakeKobo) inStep(label string) {
	k.e.t.Helper()
	want := k.e.lines("SELECT b.uuid || ' ' || b.title || CASE WHEN r.status = 'read' THEN ' finished' ELSE '' END FROM books b LEFT JOIN reading_states r ON r.book_id = b.id")
	var have []string
	for u, title := range k.name {
		s := u + " " + title
		if k.done[u] {
			s += " finished"
		}
		have = append(have, s)
	}
	slices.Sort(have)
	if !slices.Equal(have, want) {
		k.e.t.Fatalf("%s: the Kobo has %d books, the library %d:\n%s", label, len(have), len(want), diff(have, want))
	}
	want = k.e.lines(`SELECT s.name || ': ' || COALESCE((SELECT group_concat(u, ' ') FROM (SELECT b.uuid AS u FROM shelf_books sb
		JOIN books b ON b.id = sb.book_id WHERE sb.shelf_id = s.id ORDER BY sb.position, sb.added_at)), '') FROM shelves s`)
	have = nil
	for name, items := range k.tags {
		have = append(have, name+": "+strings.Join(items, " "))
	}
	slices.Sort(have)
	if !slices.Equal(have, want) {
		k.e.t.Fatalf("%s: collections\n%s", label, diff(have, want))
	}
}

// diff lists what only one of two lists has.
func diff(have, want []string) string {
	var out []string
	for _, h := range have {
		if !slices.Contains(want, h) {
			out = append(out, "only on the Kobo: "+h)
		}
	}
	for _, w := range want {
		if !slices.Contains(have, w) {
			out = append(out, "missing on the Kobo: "+w)
		}
	}
	return strings.Join(out, "\n")
}

// lines are the rows of a one-column query, sorted.
func (e *env) lines(q string, args ...any) []string {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, q, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// confirmed is what the server knows the device has, as "<title> <status>"
// (", removed" when removed there) and "tag <shelf>".
func (e *env) confirmed(d Device) []string {
	e.t.Helper()
	return e.lines(`SELECT COALESCE(b.title, db.book_uuid) || ' ' || COALESCE(db.kobo_status, '-') || CASE db.archived WHEN 1 THEN ', removed' ELSE '' END
			FROM kobo_device_books db LEFT JOIN books b ON b.uuid = db.book_uuid WHERE db.device_id = ?1
		UNION ALL SELECT 'tag ' || tag_id FROM kobo_device_tags WHERE device_id = ?1`, d.ID)
}

// pending is what is on the way to the device, as "put <title> <status>",
// "delete <uuid>", "status <title> <status>" and "put tag <id>".
func (e *env) pending(d Device) []string {
	e.t.Helper()
	return e.lines(`SELECT p.op || CASE p.kind WHEN 'tag' THEN ' tag ' ELSE ' ' END || COALESCE(b.title, p.item) || COALESCE(' ' || p.kobo_status, '')
		FROM kobo_sync_pending p LEFT JOIN books b ON p.kind = 'book' AND b.uuid = p.item WHERE p.device_id = ?`, d.ID)
}

// rowsOf is everything stored about a device's sync, to compare as a whole.
func (e *env) rowsOf(d Device) string {
	e.t.Helper()
	var out []string
	for _, q := range []string{
		"SELECT json_array('device', last_sync_at, sync_issued, sync_confirmed) FROM kobo_devices WHERE id = ?",
		"SELECT json_array('book', book_uuid, version, archived, kobo_status, synced_at) FROM kobo_device_books WHERE device_id = ?",
		"SELECT json_array('tag', tag_id, version) FROM kobo_device_tags WHERE device_id = ?",
		"SELECT json_array('pending', receipt, kind, item, op, version, kobo_status, sent_at) FROM kobo_sync_pending WHERE device_id = ?",
	} {
		out = append(out, e.lines(q, d.ID)...)
	}
	return strings.Join(out, "\n")
}

func (e *env) expectRows(label string, got []string, want ...string) {
	e.t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("%s:\n got  %q\n want %q", label, got, want)
	}
}

// syncFails runs a sync round that the server cannot answer.
func (k *fakeKobo) syncFails() {
	k.e.t.Helper()
	res, body := k.e.do("GET", k.e.base(k.dev)+"/v1/library/sync", "", "X-Kobo-SyncToken", k.tok)
	if res.StatusCode != http.StatusInternalServerError {
		k.e.t.Fatalf("sync: %d %s", res.StatusCode, body)
	}
}

// tokenJSON is what a BookServer token says.
func tokenJSON(tok string) map[string]any {
	t := parseToken(tok)
	data, _ := json.Marshal(t)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out
}
