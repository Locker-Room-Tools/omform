package language

import "testing"

func TestPolicy(t *testing.T) {
	for _, c := range []struct {
		entry string
		kind  Kind
	}{
		{"src/App.SLN", CSharp}, {"App.slnx", CSharp}, {"tsconfig.json", TypeScript},
		{"nested/tsconfig.json", Unknown}, {"TSCONFIG.JSON", Unknown}, {"../App.sln", Unknown}, {"go.mod", Go}, {"nested/go.mod", Unknown}, {"", Unknown},
	} {
		k := ForEntry(c.entry)
		if k != c.kind {
			t.Errorf("%q resolved to %v, want %v", c.entry, k, c.kind)
			continue
		}
		cs, ts := k == CSharp, k == TypeScript
		if k.AllowsEntryOnly() != (ts || k == Go) {
			t.Errorf("%q has incorrect entry-only policy", c.entry)
		}
		if k.SupportsDisposableCopy() != cs || k.SupportsChangeSignature() != (cs || k == Go) {
			t.Errorf("%q has incorrect operation capabilities", c.entry)
		}
		if k.SkipDir("bin") != cs || k.SkipDir("obj") != cs || k.SkipDir("src") {
			t.Errorf("%q has incorrect directory exclusions", c.entry)
		}
		if k.Source("x.go") != (k == Go) || k.Source("lib/File.CS") != cs ||
			k.Source("app/main.ts") != ts || k.Source("obj/main.js") != ts {
			t.Errorf("%q has incorrect source membership", c.entry)
		}
		for _, bad := range []string{"../a.ts", "../a.cs", "a.tsx", "a.TS", "go.mod"} {
			if k.Source(bad) {
				t.Fatal(c.entry, bad)
			}
		}
	}
}
