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
		cs, ts := c.kind == CSharp, c.kind == TypeScript
		if k != c.kind || k.Source("x.go") != (k == Go) || k.Disposable() != cs || k.ChangeSignature() != cs || k.SkipDir("bin") != cs || k.SkipDir("obj") != cs || k.SkipDir("src") || k.Source("lib/File.CS") != cs || k.Source("app/main.ts") != ts || k.Source("obj/main.js") != ts {
			t.Fatal(c.entry)
		}
		for _, bad := range []string{"../a.ts", "../a.cs", "a.tsx", "a.TS", "go.mod"} {
			if k.Source(bad) {
				t.Fatal(c.entry, bad)
			}
		}
	}
}
