package hardcover

// Timing of the sync preview at the real library's size (PERF-01 part 2),
// on the same fixture as the duplicate list (dupbench_test.go). "warm" is a
// preview while the cached shelves stay the same (the twins are known);
// "cold" is the first one after they changed.
//
//	go test ./internal/hardcover -run '^$' -bench SyncPreview -benchmem

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkSyncPreview(b *testing.B) {
	ctx := context.Background()
	for _, n := range []int{420, 1000} {
		for _, missing := range []bool{false, true} {
			for _, cold := range []bool{false, true} {
				name := fmt.Sprintf("books=%d/missingHalf=%v/warm", n, missing)
				if cold {
					name = fmt.Sprintf("books=%d/missingHalf=%v/cold", n, missing)
				}
				b.Run(name, func(b *testing.B) {
					svc := dupPerfFixture(b, n, missing)
					if _, err := svc.SyncPreview(ctx, nil); err != nil { // fills the shelf cache, as in a running server
						b.Fatal(err)
					}
					b.ResetTimer()
					for range b.N {
						if cold {
							b.StopTimer()
							svc.shelfMu.Lock()
							svc.shelfCache = nil
							svc.shelfMu.Unlock()
							b.StartTimer()
						}
						if _, err := svc.SyncPreview(ctx, nil); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
