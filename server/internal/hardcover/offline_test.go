package hardcover

import (
	"os"
	"testing"

	"bookserver/internal/offline"
)

// These tests never leave this machine (see docs/testing.md).
func TestMain(m *testing.M) { os.Exit(offline.Main(m)) }
