package jobs

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"bookserver/internal/store/dbq"
)

// TaskInfo describes one task: a kind of job, or one variant of a kind (the
// Hardcover refresh is a quick and a full task). Tasks group the runs of a
// job in GET /jobs/tasks, so a job that runs every 30 minutes is one row.
type TaskInfo struct {
	Title       string
	Description string
	// Every is the schedule in words ("every 30 minutes"); set for tasks
	// that run by themselves.
	Every string
	// Next tells when a recurring task runs next, or why it does not run
	// now (paused, with a zero time). May be nil.
	Next func(ctx context.Context) (next time.Time, paused string)
}

// Task is a task with how its runs went.
type Task struct {
	Key  string
	Kind string
	TaskInfo
	NextRunAt *time.Time
	Paused    string
	Active    *dbq.Job // running now, else the next waiting run
	Running   int      // runs going now
	Waiting   int      // runs waiting for their turn
	// WaitingFor is the title of the running task this one waits for: both
	// are in one lane (Kind.Lane). Empty when it waits for a free worker.
	WaitingFor    string
	LastRun       *dbq.Job // latest finished run
	LastSuccessAt *time.Time
	Runs, Failed  int
	Recent        []RunOutline // latest finished runs, newest first
	order         int
}

type RunOutline struct {
	ID         int64
	Status     string
	FinishedAt *time.Time
}

const recentRuns = 12

type describedTask struct {
	kind string
	info TaskInfo
}

// DescribeTask names the task of a job kind, or of one variant of it (what
// the kind's Variant returns for its params; "" for the whole kind).
func (m *Manager) DescribeTask(kind, variant string, info TaskInfo) {
	key := kind
	if variant != "" {
		key += "." + variant
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks == nil {
		m.tasks = map[string]describedTask{}
	}
	if _, ok := m.tasks[key]; !ok {
		m.taskOrder = append(m.taskOrder, key)
	}
	m.tasks[key] = describedTask{kind, info}
}

func (m *Manager) taskKey(kind, params string) string {
	m.mu.Lock()
	k, ok := m.kinds[kind]
	m.mu.Unlock()
	if ok && k.Variant != nil {
		if v := k.Variant(json.RawMessage(params)); v != "" {
			return kind + "." + v
		}
	}
	return kind
}

// Tasks lists every task once, in a fixed order: recurring ones first, then
// the other described tasks (both in the order they were described), then
// the rest by title. The order never depends on which job ran last.
func (m *Manager) Tasks(ctx context.Context) ([]Task, error) {
	rows, err := m.store.RQ.ListJobOutlines(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	infos := make(map[string]describedTask, len(m.tasks))
	for k, v := range m.tasks {
		infos[k] = v
	}
	order := map[string]int{}
	for i, k := range m.taskOrder {
		order[k] = i
	}
	titles, lanes := map[string]string{}, map[string]string{}
	for k, v := range m.kinds {
		titles[k] = v.Title
		lanes[k] = v.Lane
	}
	m.mu.Unlock()

	byKey := map[string]*Task{}
	get := func(key, kind string) *Task {
		t := byKey[key]
		if t == nil {
			d, ok := infos[key]
			info := d.info
			if !ok {
				info = TaskInfo{Title: titles[kind]}
				if info.Title == "" {
					info.Title = kind
				}
			}
			o, described := order[key]
			if !described {
				o = len(order)
			}
			t = &Task{Key: key, Kind: kind, TaskInfo: info, order: o, Recent: []RunOutline{}}
			byKey[key] = t
		}
		return t
	}
	var runningIDs, queuedIDs, lastIDs = map[string]int64{}, map[string]int64{}, map[string]int64{}
	for _, r := range rows {
		key := m.taskKey(r.Kind, r.Params)
		t := get(key, r.Kind)
		var fin *time.Time
		if r.FinishedAt.Valid {
			ft := r.FinishedAt.Time
			fin = &ft
		}
		switch r.Status {
		case "running":
			t.Running++
			if _, ok := runningIDs[key]; !ok {
				runningIDs[key] = r.ID
			}
			continue
		case "queued":
			t.Waiting++
			queuedIDs[key] = r.ID // rows are newest first: ends on the oldest, which runs next
			continue
		case "failed":
			t.Failed++
		case "done":
			if t.LastSuccessAt == nil {
				t.LastSuccessAt = fin
			}
		}
		t.Runs++
		if _, ok := lastIDs[key]; !ok {
			lastIDs[key] = r.ID
		}
		if len(t.Recent) < recentRuns {
			t.Recent = append(t.Recent, RunOutline{ID: r.ID, Status: r.Status, FinishedAt: fin})
		}
	}
	// Described tasks that have not run yet still show (they are scheduled).
	for key, d := range infos {
		if _, ok := byKey[key]; !ok && d.info.Every != "" {
			get(key, d.kind)
		}
	}
	load := func(id int64) *dbq.Job {
		j, err := m.store.RQ.GetJob(ctx, id)
		if err != nil {
			return nil
		}
		return &j
	}
	laneBusy := map[string]string{} // lane -> title of the task running in it
	for _, t := range byKey {
		if l := lanes[t.Kind]; l != "" && t.Running > 0 {
			laneBusy[l] = t.Title
		}
	}
	out := make([]Task, 0, len(byKey))
	for key, t := range byKey {
		if id, ok := runningIDs[key]; ok {
			t.Active = load(id)
		} else if id, ok := queuedIDs[key]; ok {
			t.Active = load(id)
		}
		if t.Waiting > 0 && t.Running == 0 && lanes[t.Kind] != "" {
			t.WaitingFor = laneBusy[lanes[t.Kind]]
		}
		if id, ok := lastIDs[key]; ok {
			t.LastRun = load(id)
		}
		if t.Next != nil {
			if next, paused := t.Next(ctx); paused != "" {
				t.Paused = paused
			} else if !next.IsZero() {
				n := next.UTC()
				t.NextRunAt = &n
			}
		}
		out = append(out, *t)
	}
	// A fixed order, so rows stay in place while jobs run: recurring tasks,
	// then the other described tasks (both in the order they were described),
	// then any others by title.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ra, rb := a.Every != "", b.Every != ""
		if ra != rb {
			return ra
		}
		if a.order != b.order {
			return a.order < b.order
		}
		if ta, tb := strings.ToLower(a.Title), strings.ToLower(b.Title); ta != tb {
			return ta < tb
		}
		return a.Key < b.Key
	})
	return out, nil
}
