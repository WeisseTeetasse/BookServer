package kobosim

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// View is what the pretend Kobo's screen shows. Any front end (the text
// console now, a web page later) draws it from State + View.
type View struct {
	Screen string `json:"screen"` // home | library | collections | collection | book
	Page   int    `json:"page"`   // library / collection page, from 1
	Item   int    `json:"item"`   // book number (book) or collection index from 1 (collection)
}

// Sim is the pretend Kobo with its screen and commands. Front ends call
// Exec and draw Status(); nothing about the device lives in a front end.
type Sim struct {
	Dev *Device
	Log *Log

	mu       sync.Mutex
	view     View
	syncing  string
	auto     time.Duration
	autoStop chan struct{}
	changed  []func()
	cmdMu    sync.Mutex // one command at a time
}

func New(dev *Device) *Sim {
	s := &Sim{Dev: dev, Log: dev.Log, view: View{Screen: "home", Page: 1}}
	dev.OnProgress = func(t string) {
		s.mu.Lock()
		s.syncing = t
		s.mu.Unlock()
		s.notify()
	}
	dev.Log.Watch(func(Line) { s.notify() })
	return s
}

// OnChange registers a function called whenever the screen may differ.
func (s *Sim) OnChange(f func()) {
	s.mu.Lock()
	s.changed = append(s.changed, f)
	s.mu.Unlock()
}

func (s *Sim) notify() {
	s.mu.Lock()
	fs := append([]func(){}, s.changed...)
	s.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

// Status is everything a front end needs to draw.
type Status struct {
	State    State         `json:"state"`
	View     View          `json:"view"`
	Syncing  string        `json:"syncing,omitempty"` // what a running sync is doing
	AutoSync time.Duration `json:"autoSyncNs,omitempty"`
}

func (s *Sim) Status() Status {
	st := s.Dev.Snapshot()
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{State: st, View: s.view, Syncing: s.syncing, AutoSync: s.auto}
}

func (s *Sim) setView(v View) {
	s.mu.Lock()
	s.view = v
	s.mu.Unlock()
	s.notify()
}

// ErrQuit is returned by Exec for "quit".
var ErrQuit = errors.New("quit")

// Command is one line of the command list: how to type it and what it does.
type Command struct {
	Use  string `json:"use"`
	What string `json:"what"`
}

// Commands is every command, in the order the console lists them. Help and
// the console's command panel are both made from it.
var Commands = []Command{
	{"sync", "sync now (\"Sync now\")"},
	{"read <#> <%> [min]", "read up to a percent"},
	{"open <#>", "open a book; asks about a newer place"},
	{"yes | no", "go to the newer place, or stay"},
	{"turn [%]", "read on in the open book (1% or to a percent)"},
	{"close [min]", "close the book after minutes in it"},
	{"finish <#>", "mark a book finished"},
	{"unread <#>", "mark a book unread (0%)"},
	{"remove <#>", "remove a book"},
	{"highlight <#> [words]", "highlight a sentence"},
	{"note <#> <your note>", "highlight with a note"},
	{"bookmark <#>", "bookmark a place"},
	{"unhighlight <id>", "delete a highlight"},
	{"highlights [#]", "list highlights"},
	{"home", "home screen"},
	{"library [page]", "all books"},
	{"next | prev", "turn the page"},
	{"collections", "list collections"},
	{"collection <#>", "books in a collection"},
	{"book <#>", "one book's details"},
	{"auto <minutes>|off", "sync by itself"},
	{"status", "device and server details"},
	{"reset yes", "factory reset"},
	{"help", "this list with more detail"},
	{"quit", "stop the pretend Kobo"},
}

// Help lists the commands.
var Help = func() string {
	var b strings.Builder
	b.WriteString("Commands (book numbers are the # on the screen):")
	for _, c := range Commands {
		fmt.Fprintf(&b, "\n  %-24s %s", c.Use, c.What)
	}
	b.WriteString("\nExamples: read 3 42 · highlight 3 the sea · note 3 so true · unhighlight 1a2b")
	return b.String()
}()

// Exec runs one command. from says who typed it ("you", "api"); commands
// from elsewhere than the console are shown in the log so you can watch.
func (s *Sim) Exec(line, from string) ([]string, error) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return nil, nil
	}
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	if from != "" && from != "you" {
		s.Log.add(Cmd, "%s: %s", from, strings.Join(fields, " "))
	}
	cmd, args := strings.ToLower(fields[0]), fields[1:]
	num := func(i int) (int, error) {
		if len(args) <= i {
			return 0, fmt.Errorf("%s needs a number", cmd)
		}
		n, err := strconv.Atoi(strings.TrimPrefix(args[i], "#"))
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", args[i])
		}
		return n, nil
	}
	switch cmd {
	case "help", "h", "?":
		return strings.Split(Help, "\n"), nil
	case "quit", "exit":
		return nil, ErrQuit
	case "sync", "s":
		return s.sync()
	case "read", "progress", "r":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		pct, err := num(1)
		if err != nil {
			return nil, errors.New("read needs a book number and a percent, e.g. read 3 42")
		}
		if pct < 0 || pct > 100 {
			return nil, errors.New("percent must be 0 to 100")
		}
		status := "Reading"
		if pct == 100 {
			status = "Finished"
		}
		minutes := byDistance
		if len(args) > 2 { // e.g. a short look, or leafing through
			if minutes, err = num(2); err != nil || minutes < 0 {
				return nil, errors.New("the minutes must be a number, e.g. read 3 42 4")
			}
		}
		return s.reading(n, status, float64(pct), minutes)
	case "finish", "done", "f":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		return s.reading(n, "Finished", 100, byDistance)
	case "unread", "u":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		return s.reading(n, "ReadyToRead", 0, byDistance)
	case "remove", "delete", "rm":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		b, err := s.Dev.Remove(n)
		if err != nil {
			return nil, err
		}
		s.Log.Goodf("Removed %q from the device; told BookServer.", b.Title)
		if v := s.Status().View; v.Screen == "book" && v.Item == n {
			s.setView(View{Screen: "library", Page: 1})
		}
		s.notify()
		return nil, nil
	case "highlight", "hl", "note", "bookmark", "dogear":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		kind, find, note := "highlight", strings.Join(args[1:], " "), ""
		switch cmd {
		case "note":
			if find == "" {
				return nil, errors.New("note needs a book number and your note, e.g. note 3 so true")
			}
			note, find = find, ""
		case "bookmark", "dogear":
			kind, find = "dogear", ""
		}
		b, a, err := s.Dev.Annotate(n, kind, find, note)
		if err != nil {
			return nil, err
		}
		switch {
		case kind == "dogear":
			s.Log.Goodf("Bookmarked %q (%s). It goes to BookServer on the next sync.", b.Title, short(a.ID))
		default:
			s.Log.Goodf("Highlighted in %q (%s): %s. It goes to BookServer on the next sync.", b.Title, short(a.ID), clip(a.Text, 80))
		}
		s.notify()
		return nil, nil
	case "unhighlight", "unhl":
		if len(args) == 0 {
			return nil, errors.New("unhighlight needs the start of an id (see highlights)")
		}
		a, err := s.Dev.Unannotate(args[0])
		if err != nil {
			return nil, err
		}
		s.Log.Goodf("Deleted %s %s. BookServer hears on the next sync.", a.Type, short(a.ID))
		s.notify()
		return nil, nil
	case "highlights", "notes", "annotations":
		st := s.Dev.Snapshot()
		uuid := ""
		if len(args) > 0 {
			n, err := num(0)
			if err != nil {
				return nil, err
			}
			b := st.ByN(n)
			if b == nil {
				return nil, fmt.Errorf("there is no book %d", n)
			}
			uuid = b.UUID
		}
		list := st.AnnotationsOf(uuid)
		if len(list) == 0 {
			return []string{"No highlights yet."}, nil
		}
		var out []string
		for _, a := range list {
			title := ""
			if b := st.Books[a.Book]; b != nil {
				title = fmt.Sprintf("#%d ", b.N)
			}
			line := fmt.Sprintf("%s %s%-9s %s", short(a.ID), title, a.Type, clip(a.Text, 70))
			if a.Note != "" {
				line += "  — " + clip(a.Note, 40)
			}
			if a.Dirty {
				line += "  (not synced)"
			}
			out = append(out, line)
		}
		return out, nil
	case "home":
		s.setView(View{Screen: "home", Page: 1})
		return nil, nil
	case "library", "lib", "l", "books":
		p := 1
		if len(args) > 0 {
			var err error
			if p, err = num(0); err != nil {
				return nil, err
			}
		}
		s.setView(View{Screen: "library", Page: max(p, 1)})
		return nil, nil
	case "next", "n", "prev", "p":
		v := s.Status().View
		if v.Screen != "library" && v.Screen != "collection" {
			v = View{Screen: "library", Page: 1}
		} else if cmd[0] == 'n' {
			v.Page++
		} else if v.Page > 1 {
			v.Page--
		}
		s.setView(v)
		return nil, nil
	case "collections", "shelves", "c":
		s.setView(View{Screen: "collections", Page: 1})
		return nil, nil
	case "collection", "shelf":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		if n < 1 || n > len(s.Dev.Snapshot().Tags) {
			return nil, fmt.Errorf("there is no collection %d", n)
		}
		s.setView(View{Screen: "collection", Page: 1, Item: n})
		return nil, nil
	case "open", "o":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		b, err := s.Dev.Open(n)
		if err != nil {
			return nil, err
		}
		s.setView(View{Screen: "book", Item: n})
		if b.Offer != nil {
			ask := fmt.Sprintf("%q is at %.0f%% here. Go to the newer place at %.0f%%? (yes or no)", b.Title, b.Progress, b.Offer.Progress)
			s.Log.Goodf("%s", ask)
			return []string{ask}, nil
		}
		at := fmt.Sprintf("%q is open at %.0f%%.", b.Title, b.Progress)
		s.Log.Infof("%s", at)
		return []string{at}, nil
	case "yes", "no", "turn", "close":
		var b *Book
		var err error
		switch cmd {
		case "yes", "no":
			b, err = s.Dev.Answer(cmd == "yes")
		case "turn":
			to := nextPage
			if len(args) > 0 {
				if to, err = num(0); err != nil {
					return nil, err
				}
				if to < 0 || to > 100 {
					return nil, errors.New("percent must be 0 to 100")
				}
			}
			b, err = s.Dev.Turn(to)
		case "close":
			minutes := 0
			if len(args) > 0 {
				if minutes, err = num(0); err != nil || minutes < 0 {
					return nil, errors.New("the minutes must be a number, e.g. close 5")
				}
			}
			b, err = s.Dev.Close(minutes)
		}
		if err != nil {
			return nil, err
		}
		at := fmt.Sprintf("%q is at %.0f%%.", b.Title, b.Progress)
		if cmd == "close" {
			at = fmt.Sprintf("Closed %q at %.0f%%; sent to BookServer.", b.Title, b.Progress)
		}
		s.Log.Infof("%s", at)
		s.notify()
		return []string{at}, nil
	case "book", "b":
		n, err := num(0)
		if err != nil {
			return nil, err
		}
		if s.Dev.Snapshot().ByN(n) == nil {
			return nil, fmt.Errorf("there is no book %d", n)
		}
		s.setView(View{Screen: "book", Item: n})
		return nil, nil
	case "auto":
		if len(args) == 0 || args[0] == "off" {
			s.setAuto(0)
			s.Log.Infof("Automatic sync is off.")
			return nil, nil
		}
		m, err := num(0)
		if err != nil || m < 1 {
			return nil, errors.New("auto needs minutes (1 or more) or off")
		}
		s.setAuto(time.Duration(m) * time.Minute)
		s.Log.Infof("Syncing by itself every %d minute(s).", m)
		return nil, nil
	case "status":
		st := s.Dev.Snapshot()
		last := "never"
		if !st.LastSync.IsZero() {
			last = st.LastSync.Format("2006-01-02 15:04:05")
		}
		token := st.Token
		if len(token) > 6 {
			token = token[:6] + "…"
		}
		return []string{
			"Device:    " + s.Dev.Name + " (" + DeviceModel + ", firmware " + AppVersion + ")",
			"Server:    " + st.Server,
			"Sync link: /kobo-sync/" + token,
			fmt.Sprintf("Books:     %d, collections: %d", len(st.Books), len(st.Tags)),
			"Last sync: " + last,
			"Data:      " + s.Dev.Dir,
		}, nil
	case "reset":
		if len(args) == 0 || args[0] != "yes" {
			return nil, errors.New(`type "reset yes" to forget every book on the pretend Kobo`)
		}
		if err := s.Dev.Reset(); err != nil {
			return nil, err
		}
		s.Log.Infof("Factory reset: the pretend Kobo forgot all its books.")
		s.setView(View{Screen: "home", Page: 1})
		return nil, nil
	}
	return nil, fmt.Errorf("unknown command %q; type help", cmd)
}

func (s *Sim) sync() ([]string, error) {
	s.Log.Infof("Sync started.")
	res, err := s.Dev.Sync()
	if err != nil {
		s.Log.Badf("Sync failed: %v", err)
		return nil, err
	}
	st := s.Dev.Snapshot()
	msg := fmt.Sprintf("Sync done in %.1fs: %s %d book(s) on the device.", res.Took.Seconds(), describe(SyncResult{}, res), len(st.Books))
	if res.Downloads > 0 || res.Failed > 0 {
		msg += fmt.Sprintf(" Downloaded %d, failed %d.", res.Downloads, res.Failed)
	}
	if h := res.Highlights; h.Sent+h.Deleted > 0 {
		msg += fmt.Sprintf(" Highlights sent: %d, deleted: %d.", h.Sent, h.Deleted)
	}
	if res.Failed > 0 || res.Highlights.Lost > 0 {
		s.Log.Warnf("%s", msg)
	} else {
		s.Log.Goodf("%s", msg)
	}
	return []string{msg}, nil
}

func (s *Sim) reading(n int, status string, pct float64, minutes int) ([]string, error) {
	b, err := s.Dev.SetReading(n, status, pct, minutes)
	if err != nil {
		if b != nil {
			s.Log.Badf("%q: %v", b.Title, err)
		}
		return nil, err
	}
	s.Log.Goodf("%q is now %s%s; sent to BookServer.", b.Title, statusWord(status), progressWord(b))
	s.notify()
	return nil, nil
}

func (s *Sim) setAuto(every time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.autoStop != nil {
		close(s.autoStop)
		s.autoStop = nil
	}
	s.auto = every
	if every <= 0 {
		return
	}
	stop := make(chan struct{})
	s.autoStop = stop
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_, _ = s.Exec("sync", "auto")
			}
		}
	}()
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
