package buildinfo

import (
	"regexp"
	"testing"
)

func TestReleaseIsAReadableVersion(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`).MatchString(Release) {
		t.Errorf("server/VERSION holds %q, want something like 1.0 or 1.2.3", Release)
	}
}
