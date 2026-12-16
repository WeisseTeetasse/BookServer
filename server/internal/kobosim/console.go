package kobosim

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// Console is the text front end: the device screen on the left, the sync
// log on the right, a command line at the bottom. It only draws and reads
// keys; everything else goes through Sim.
type Console struct {
	Sim *Sim

	mu      sync.Mutex
	scroll  []Line // log lines and command output, newest last
	input   []rune
	history []string
	hpos    int
	busy    string
	dirty   chan struct{}
	quit    chan struct{}
}

func NewConsole(s *Sim) *Console {
	c := &Console{Sim: s, dirty: make(chan struct{}, 1), quit: make(chan struct{})}
	for _, ln := range s.Log.Last(200) {
		c.scroll = append(c.scroll, ln)
	}
	s.Log.Watch(func(ln Line) {
		c.mu.Lock()
		c.push(ln)
		c.mu.Unlock()
		c.redraw()
	})
	s.OnChange(c.redraw)
	return c
}

func (c *Console) push(ln Line) {
	c.scroll = append(c.scroll, ln)
	if len(c.scroll) > 2000 {
		c.scroll = c.scroll[len(c.scroll)-2000:]
	}
}

func (c *Console) say(lvl Level, text string) {
	c.mu.Lock()
	for _, t := range strings.Split(text, "\n") {
		c.push(Line{At: time.Now(), Text: t, lvl: lvl})
	}
	c.mu.Unlock()
	c.redraw()
}

func (c *Console) redraw() {
	select {
	case c.dirty <- struct{}{}:
	default:
	}
}

// Run takes over the terminal until "quit".
func (c *Console) Run() error {
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)
	os.Stdout.WriteString("\x1b[?1049h\x1b[H\x1b[2J")
	defer os.Stdout.WriteString("\x1b[?25h\x1b[?1049l")

	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)

	keys := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				close(keys)
				return
			}
			keys <- append([]byte{}, buf[:n]...)
		}
	}()

	c.say(Info, "Type help for the commands. Detach from tmux with Ctrl-b d.")
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	c.draw()
	for {
		select {
		case <-c.quit:
			return nil
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			c.key(k)
		case <-c.dirty:
			time.Sleep(15 * time.Millisecond) // gather bursts
		case <-winch:
			os.Stdout.WriteString("\x1b[2J")
		case <-tick.C:
		}
		c.draw()
	}
}

func (c *Console) key(k []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(k) > 0 {
		switch b := k[0]; {
		case b == 0x1b: // escape sequences: arrows for history
			if len(k) >= 3 && k[1] == '[' {
				switch k[2] {
				case 'A':
					if c.hpos > 0 {
						c.hpos--
						c.input = []rune(c.history[c.hpos])
					}
				case 'B':
					if c.hpos < len(c.history) {
						c.hpos++
						c.input = nil
						if c.hpos < len(c.history) {
							c.input = []rune(c.history[c.hpos])
						}
					}
				}
				k = k[3:]
				continue
			}
			k = k[1:]
		case b == '\r' || b == '\n':
			line := strings.TrimSpace(string(c.input))
			c.input = nil
			k = k[1:]
			if line == "" {
				continue
			}
			c.history = append(c.history, line)
			c.hpos = len(c.history)
			c.push(Line{At: time.Now(), Text: line, lvl: Cmd})
			go c.run(line)
		case b == 127 || b == 8:
			if len(c.input) > 0 {
				c.input = c.input[:len(c.input)-1]
			}
			k = k[1:]
		case b == 3: // Ctrl-C clears the line
			c.input = nil
			c.push(Line{At: time.Now(), Text: "To leave, detach with Ctrl-b d. To stop the pretend Kobo, type quit.", lvl: Info})
			k = k[1:]
		case b == 21: // Ctrl-U
			c.input = nil
			k = k[1:]
		case b < 32:
			k = k[1:]
		default:
			r, size := utf8.DecodeRune(k)
			if r != utf8.RuneError {
				c.input = append(c.input, r)
			}
			k = k[size:]
		}
	}
}

func (c *Console) run(line string) {
	c.mu.Lock()
	c.busy = line
	c.mu.Unlock()
	out, err := c.Sim.Exec(line, "you")
	c.mu.Lock()
	c.busy = ""
	c.mu.Unlock()
	if errors.Is(err, ErrQuit) {
		close(c.quit)
		return
	}
	if len(out) > 0 && !strings.HasPrefix(strings.ToLower(line), "sync") {
		c.say(Info, strings.Join(out, "\n"))
	}
	if err != nil && !strings.HasPrefix(strings.ToLower(line), "sync") { // sync logs its own failure
		c.say(Bad, err.Error())
	}
	c.redraw()
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func (c *Console) draw() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w < 20 || h < 10 {
		w, h = 100, 30
	}
	st := c.Sim.Status()
	c.mu.Lock()
	scroll := append([]Line{}, c.scroll...)
	input := string(c.input)
	busy := c.busy
	c.mu.Unlock()

	rows := h - 1 // last row: command line
	var frame []string
	if w >= ScreenWidth+30 {
		dev := Render(st, rows, time.Now())
		logW := w - ScreenWidth - 1
		cmds := commandPane(logW, rows/2)
		logLines := append(cmds, c.logPane(scroll, logW, rows-len(cmds))...)
		for i := 0; i < rows; i++ {
			left := strings.Repeat(" ", ScreenWidth)
			if i < len(dev) {
				left = dev[i]
			}
			frame = append(frame, left+" "+logLines[i])
		}
	} else {
		devRows := min(rows*3/5, 30)
		dev := Render(st, devRows, time.Now())
		for _, l := range dev {
			frame = append(frame, l)
		}
		cmds := commandPane(w, (rows-len(dev))/2)
		frame = append(frame, cmds...)
		frame = append(frame, c.logPane(scroll, w, rows-len(dev)-len(cmds))...)
	}
	prompt := "kobo> "
	if busy != "" {
		prompt = "kobo (" + firstWord(busy) + "…)> "
	}
	var sb strings.Builder
	sb.WriteString("\x1b[?25l\x1b[H")
	for _, l := range frame {
		sb.WriteString(l)
		sb.WriteString("\x1b[K\r\n")
	}
	line := prompt + input
	sb.WriteString("\x1b[1m" + prompt + "\x1b[0m" + input + "\x1b[K")
	sb.WriteString(fmt.Sprintf("\x1b[%d;%dH\x1b[?25h", h, min(width(line)+1, w)))
	os.Stdout.WriteString(sb.String())
}

// commandPane: every command, always on screen, in as many columns as fit,
// at most maxRows lines (title included).
func commandPane(w, maxRows int) []string {
	if maxRows < 2 {
		return nil
	}
	useW := 0
	for _, c := range Commands {
		useW = max(useW, width(c.Use))
	}
	head := "\x1b[2m── COMMANDS " + strings.Repeat("─", max(0, w-12)) + "\x1b[0m"
	var cells []string
	colW := 0
	for cols := 3; cols >= 1; cols-- {
		colW = (w - 3*(cols-1)) / cols
		rows := (len(Commands) + cols - 1) / cols
		if cols == 1 && rows > maxRows-1 {
			// Too little room for a line each: just the commands, wrapped.
			out := []string{head}
			line := ""
			for _, c := range Commands {
				switch {
				case line == "":
					line = c.Use
				case width(line)+3+width(c.Use) <= w:
					line += " · " + c.Use
				default:
					out = append(out, line)
					line = c.Use
				}
			}
			out = append(out, line)
			return out[:min(len(out), maxRows)]
		}
		if (colW >= useW+16 && rows <= maxRows-1) || cols == 1 {
			cells = make([]string, 0, len(Commands))
			for _, c := range Commands {
				what := c.What
				if colW < useW+1+width(what) {
					what = pad(what, max(colW-useW-1, 1))
				}
				cells = append(cells, pad("\x1b[1m"+pad(c.Use, useW)+"\x1b[0m "+what, colW+8))
			}
			out := []string{head}
			for r := 0; r < rows && len(out) < maxRows; r++ {
				var line []string
				for col := 0; col < cols; col++ {
					if i := col*rows + r; i < len(cells) {
						line = append(line, cells[i])
					}
				}
				out = append(out, strings.TrimRight(strings.Join(line, "   "), " "))
			}
			return out
		}
	}
	return nil
}

// logPane: the newest log lines, wrapped to w, exactly rows lines long.
func (c *Console) logPane(scroll []Line, w, rows int) []string {
	title := " SYNC LOG "
	head := "\x1b[2m" + "──" + title + strings.Repeat("─", max(0, w-2-width(title))) + "\x1b[0m"
	var out []string
	for i := len(scroll) - 1; i >= 0 && len(out) < rows-1; i-- {
		ln := scroll[i]
		plain := Format(ln, false)
		parts := wrapHard(plain, w, 11)
		for j := len(parts) - 1; j >= 0 && len(out) < rows-1; j-- {
			out = append(out, colorize(ln.lvl, pad(parts[j], w)))
		}
	}
	for len(out) < rows-1 {
		out = append(out, strings.Repeat(" ", w))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return append([]string{head}, out...)
}

func colorize(lvl Level, s string) string {
	code := map[Level]string{Good: "32", Warn: "33", Bad: "31", Cmd: "36;1"}[lvl]
	if code == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// wrapHard splits s into lines of at most w runes, continuation lines
// indented by indent spaces.
func wrapHard(s string, w, indent int) []string {
	if w < indent+10 {
		indent = 0
	}
	var out []string
	r := []rune(s)
	first := true
	for len(r) > 0 {
		lim := w
		prefix := ""
		if !first {
			lim = w - indent
			prefix = strings.Repeat(" ", indent)
		}
		if len(r) <= lim {
			out = append(out, prefix+string(r))
			break
		}
		cut := lim
		for i := lim; i > lim/2; i-- {
			if r[i] == ' ' {
				cut = i
				break
			}
		}
		out = append(out, prefix+string(r[:cut]))
		r = []rune(strings.TrimLeft(string(r[cut:]), " "))
		first = false
	}
	return out
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return s
}

// Plain prints the log to stdout, for running without a terminal.
func Plain(s *Sim) {
	s.Log.Watch(func(ln Line) { fmt.Println(Format(ln, false)) })
}
