package emit

import (
	"strings"
	"testing"
)

func TestStagedTirNameValidation(t *testing.T) {
	for _, name := range []string{"../x.tir", "a/b.tir", "a\\b.tir", "a..b.tir", "x.zip", strings.Repeat("a", 177) + ".tir"} {
		if _, err := stagedTirName(name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	got, err := stagedTirName(strings.Repeat("a", 175) + " .tir")
	if err != nil || len(got) != 180 {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
