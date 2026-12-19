package kobosim

import (
	"os"
	"testing"

	offlinetest "bookserver/internal/offline"
)

// These tests never leave this machine (see docs/testing.md).
func TestMain(m *testing.M) { os.Exit(offlinetest.Main(m)) }
