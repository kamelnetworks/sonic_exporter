package main

import "testing"

func TestNormalizeVersion(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{"v0.2.6", "0.2.6"},
		{"0.2.6", "0.2.6"},
		{" v1.2.3\n", "1.2.3"},
		{"(devel)", "(devel)"},
	} {
		if got := normalizeVersion(test.input); got != test.want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestBuildInfoUsesInjectedVersion(t *testing.T) {
	oldVersion, oldHash := Version, GitHash
	t.Cleanup(func() {
		Version, GitHash = oldVersion, oldHash
	})

	Version = "v0.2.6"
	GitHash = "1a01d0b"

	bi := getBuildInfo()
	if bi.version != "0.2.6" {
		t.Fatalf("build info version = %q, want %q", bi.version, "0.2.6")
	}
	if bi.gitHash != "1a01d0b" {
		t.Fatalf("build info git hash = %q, want %q", bi.gitHash, "1a01d0b")
	}
}
