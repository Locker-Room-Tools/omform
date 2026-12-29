package golang

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestVerifyOnlyTypedSites(t *testing.T) {
	before := application.Snapshot{"a.go": {Data: []byte("Get Get")}}
	for _, tc := range []struct {
		data  string
		extra bool
		why   string
	}{
		{"Read Get", false, ""}, {"Read Read", false, "rename_conflict"}, {"Get Get", false, "rename_conflict"}, {"Read Get", true, "rename_conflict"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if tc.extra {
			if err := os.WriteFile(filepath.Join(dir, "extra.go"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		_, why := verify(dir, before, sites{"a.go": {0}}, "Get", "Read")
		if why != tc.why {
			t.Fatal(tc, why)
		}
	}
}
