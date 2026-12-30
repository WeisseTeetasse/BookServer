package api

import (
	"context"
	"time"

	"bookserver/internal/sysinfo"
)

func (s *Server) collector() *sysinfo.Collector {
	return &sysinfo.Collector{Store: s.Store, Paths: s.Paths, Build: s.Version, StartedAt: s.StartedAt}
}

// GetSystemProcessor watches processor use for a moment.
func (s *Server) GetSystemProcessor(ctx context.Context, _ GetSystemProcessorRequestObject) (GetSystemProcessorResponseObject, error) {
	p, err := s.collector().Processor(ctx)
	if err != nil {
		return nil, err
	}
	return GetSystemProcessor200JSONResponse{AppPercent: p.AppPercent, MachinePercent: p.MachinePercent}, nil
}

// GetSystemInfo measures once; the numbers are sysinfo's.
func (s *Server) GetSystemInfo(ctx context.Context, _ GetSystemInfoRequestObject) (GetSystemInfoResponseObject, error) {
	info, err := s.collector().Collect(ctx)
	if err != nil {
		return nil, err
	}
	var out GetSystemInfo200JSONResponse
	a, m, st, l := info.App, info.Machine, info.Storage, info.Library
	if a.Build != "" && a.Build != "dev" {
		out.App.Build = &a.Build
	}
	out.App.Version, out.App.GoVersion, out.App.Platform, out.App.Container = a.Version, a.GoVersion, a.Platform, a.Container
	out.App.StartedAt, out.App.UptimeSeconds = a.StartedAt, seconds(a.Uptime)
	out.App.MemoryBytes, out.App.PeakMemoryBytes = a.MemoryBytes, a.PeakMemoryBytes
	out.App.CpuSeconds = a.CPUTime.Seconds()
	if m.Model != "" {
		out.Machine.Model = &m.Model
	}
	out.Machine.Cores, out.Machine.TemperatureC = m.Cores, m.TemperatureC
	if m.Load != nil {
		out.Machine.Load = &m.Load
	}
	out.Machine.MemoryTotalBytes, out.Machine.MemoryAvailableBytes = m.MemoryTotalBytes, m.MemoryAvailableBytes
	if m.Uptime != nil {
		up := seconds(*m.Uptime)
		out.Machine.UptimeSeconds = &up
	}
	out.Storage.DatabaseBytes, out.Storage.SearchIndexBytes = st.DatabaseBytes, st.SearchIndexBytes
	out.Storage.BooksBytes, out.Storage.CoversBytes, out.Storage.OtherBytes = st.BooksBytes, st.CoversBytes, st.OtherBytes
	out.Storage.Incomplete = st.Incomplete
	out.Storage.DiskTotalBytes, out.Storage.DiskFreeBytes = st.DiskTotalBytes, st.DiskFreeBytes
	out.Library.Books, out.Library.Files, out.Library.Authors = l.Books, l.Files, l.Authors
	out.Library.Series, out.Library.Highlights, out.Library.SqliteVersion = l.Series, l.Highlights, l.SQLiteVersion
	out.Library.ContentsFilled, out.Library.ContentsUnchecked = l.ContentsFilled, l.ContentsUnchecked
	out.Libraries = make([]struct {
		Direct  bool   `json:"direct"`
		Name    string `json:"name"`
		Version string `json:"version"`
	}, len(info.Libraries))
	for i, mod := range info.Libraries {
		out.Libraries[i].Name, out.Libraries[i].Version, out.Libraries[i].Direct = mod.Name, mod.Version, mod.Direct
	}
	return out, nil
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }
