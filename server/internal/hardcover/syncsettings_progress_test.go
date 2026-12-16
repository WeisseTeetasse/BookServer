package hardcover

import "testing"

// Progress comes only from the Kobo: it may go to Hardcover, never come from it.
func TestProgressRuleKoboOnly(t *testing.T) {
	for dir, ok := range map[string]bool{DirTo: true, DirOff: true, DirBoth: false, DirFrom: false} {
		s := DefaultSyncSettings()
		s.Progress = dir
		if err := s.Validate(); (err == nil) != ok {
			t.Errorf("progress %q: err %v", dir, err)
		}
	}
}
