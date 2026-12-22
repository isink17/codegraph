package codegraph

import (
	"os"
	"strings"
	"testing"
)

// The binary embeds the root files themselves, so there is no second copy to
// drift; this pins the embedded text to the canonical LF form of the root files.
func TestEmbeddedNoticesMatchRootFiles(t *testing.T) {
	for name, embedded := range map[string]string{"LICENSE": License, "THIRD_PARTY_NOTICES": ThirdPartyNotices} {
		disk, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		canonical := strings.ReplaceAll(string(disk), "\r\n", "\n")
		if embedded == "" || canonical != embedded {
			t.Errorf("embedded %s differs from the file on disk", name)
		}
		// .gitattributes pins LF, so every platform's binary prints the
		// same bytes even from a Windows checkout with autocrlf.
		if strings.Contains(canonical, "\r") {
			t.Errorf("embedded %s contains CR line endings", name)
		}
	}
}
