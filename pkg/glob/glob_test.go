package glob

import "testing"

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"**/*.md", "README.md", true},
		{"**/*.md", "docs/adr/0001.md", true},
		{"docs/**", "docs/a/b.txt", true},
		{"docs/*.md", "docs/a/b.md", false},
		{"tests/**", "src/tests/x", false},
		{"[", "[", false},
		{"tests/**", "tests/unit/deep/x.py", true},
		{"**/*_test.go", "b_test.go", true},
		{"**/*_test.go", "pkg/a/b.go", false},
		{"Makefile", "sub/Makefile", false},
		{"/tests/**", "tests/a", true},
	} {
		if got := Match(c.pattern, c.name); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
	if Valid("docs/[") || Valid("") || !Valid("**/*.md") {
		t.Error("Valid")
	}
}
