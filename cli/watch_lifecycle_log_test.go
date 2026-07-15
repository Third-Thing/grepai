package cli

import (
	"strings"
	"testing"
	"time"
)

func TestFormatIndexedFileLog(t *testing.T) {
	mod := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC).Unix()
	got := formatIndexedFileLog("src/a.go", mod, "deadbeef", 3)
	wantParts := []string{
		"Indexed src/a.go",
		"mtime=2026-07-14T12:00:00Z",
		"hash=deadbeef",
		"chunks=3",
	}
	for _, part := range wantParts {
		if !strings.Contains(got, part) {
			t.Fatalf("formatIndexedFileLog missing %q in %q", part, got)
		}
	}
}
