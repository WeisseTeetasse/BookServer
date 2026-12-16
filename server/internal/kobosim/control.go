package kobosim

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Control is the simulator's small HTTP API, for tests, scripts and a web
// front end later. It listens on localhost only.
//
//	POST /cmd     body: a command line (text) or {"cmd": "..."} -> {"output": [...], "error": "..."}
//	GET  /status  the device state and what the screen shows
//	GET  /log?n=  the newest log lines
func Control(s *Sim) http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
	}
	mux.HandleFunc("POST /cmd", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		line := strings.TrimSpace(string(data))
		if strings.HasPrefix(line, "{") {
			var req struct {
				Cmd string `json:"cmd"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
				return
			}
			line = req.Cmd
		}
		if f := strings.Fields(line); len(f) > 0 && (f[0] == "quit" || f[0] == "exit") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "quit only works in the console"})
			return
		}
		out, err := s.Exec(line, "api")
		resp := map[string]any{"output": out}
		status := http.StatusOK
		if err != nil {
			resp["error"] = err.Error()
			status = http.StatusUnprocessableEntity
		}
		if out == nil {
			resp["output"] = []string{}
		}
		writeJSON(w, status, resp)
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("GET /log", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 {
			n = 100
		}
		writeJSON(w, http.StatusOK, s.Log.Last(n))
	})
	return mux
}

// Send runs one command on a running simulator through its API.
func Send(addr, line string) ([]string, error) {
	body, _ := json.Marshal(map[string]string{"cmd": line})
	resp, err := http.Post("http://"+addr+"/cmd", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Output []string `json:"output"`
		Error  string   `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return out.Output, errors.New(out.Error)
	}
	return out.Output, nil
}
