package typescript

import (
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestRejectInvalidLocations(t *testing.T) {
	r := application.Rename{File: "lib/a.ts", Symbol: "A.run()", NewName: "go"}
	files := map[string]string{r.File: "run()", "tsconfig.json": "run"}
	for _, edits := range [][]location{
		{{r.File, 1}},
		{{r.File, 0}, {r.File, 0}},
		{{r.File, 0}, {"tsconfig.json", 0}},
		{{r.File, 0}, {"../lib/a.ts", 0}},
		{{r.File, 0}, {r.File, -1}},
	} {
		got := (reply{Old: "run", Edits: edits}).changes(files, []string{r.File}, r)
		if len(got) != 0 {
			t.Fatal("accepted invalid locations", edits)
		}
	}
}
