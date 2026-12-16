// Command contentbench measures searching inside books: how much text the
// EPUBs in a folder hold, how large the content index gets and how long
// indexing and searching take. It writes only the index file it is given.
//
//	contentbench -dir /path/to/books -out /path/to/bench.db [-stored]
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"bookserver/internal/content"
)

func main() {
	dir := flag.String("dir", "", "folder with EPUBs (searched recursively; .kepub.epub skipped)")
	out := flag.String("out", "", "index file to write (removed first)")
	stored := flag.Bool("stored", false, "keep the text in the index too")
	flag.Parse()
	if *dir == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	for _, p := range []string{*out, *out + "-wal", *out + "-shm"} {
		os.Remove(p)
	}
	ctx := context.Background()
	ix, err := content.Open(ctx, *out, *stored)
	if err != nil {
		panic(err)
	}
	var files []string
	filepath.WalkDir(*dir, func(p string, d fs.DirEntry, err error) error {
		l := strings.ToLower(p)
		if err == nil && !d.IsDir() && strings.HasSuffix(l, ".epub") && !strings.HasSuffix(l, ".kepub.epub") {
			files = append(files, p)
		}
		return nil
	})
	var epubBytes int64
	var tExtract, tPut time.Duration
	var peak uint64
	start := time.Now()
	for i, f := range files {
		if fi, err := os.Stat(f); err == nil {
			epubBytes += fi.Size()
		}
		t0 := time.Now()
		pages, xerr := content.Extract(f)
		t1 := time.Now()
		if err := ix.Put(ctx, int64(i+1), "bench", pages, xerr); err != nil {
			panic(err)
		}
		tExtract += t1.Sub(t0)
		tPut += time.Since(t1)
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		peak = max(peak, ms.HeapInuse)
	}
	total := time.Since(start)
	t0 := time.Now()
	if err := ix.Optimize(ctx); err != nil {
		panic(err)
	}
	tOpt := time.Since(t0)
	st, _ := ix.Stats(ctx)
	mb := func(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }
	fmt.Printf("books           %d (%d failed)\n", st.Books, st.Failed)
	fmt.Printf("pages           %d\n", st.Pages)
	fmt.Printf("EPUB files      %s\n", mb(epubBytes))
	fmt.Printf("plain text      %s\n", mb(st.Chars))
	fmt.Printf("index file      %s (stored text: %v)\n", mb(st.SizeBytes), *stored)
	fmt.Printf("time            %s total: extract %s, index %s, optimize %s\n",
		total.Round(time.Millisecond), tExtract.Round(time.Millisecond), tPut.Round(time.Millisecond), tOpt.Round(time.Millisecond))
	fmt.Printf("per book        %s\n", (total / time.Duration(max(1, len(files)))).Round(time.Millisecond))
	fmt.Printf("heap peak       %s\n", mb(int64(peak)))

	for _, q := range []string{"dragon", "sword", "the", "\"she said nothing\"", "quantum entanglement", "Sanderson", "xyzzyq"} {
		t0 := time.Now()
		n, err := ix.CountMatches(ctx, q)
		if err != nil {
			fmt.Printf("query %-24q error %v\n", q, err)
			continue
		}
		fmt.Printf("query %-24q %4d pages in %s\n", q, n, time.Since(t0).Round(time.Microsecond))
	}
}
