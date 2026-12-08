package buildinfo

import "testing"

func TestStringIncludesBuildMetadata(t *testing.T) {
	originalVersion, originalCommit, originalBuildDate := Version, Commit, BuildDate
	t.Cleanup(func() {
		Version, Commit, BuildDate = originalVersion, originalCommit, originalBuildDate
	})

	Version = "1.2.3"
	Commit = "abc1234"
	BuildDate = "2026-12-08T10:30:00Z"

	const want = "devops version 1.2.3 (commit: abc1234, built: 2026-12-08T10:30:00Z)"
	if got := String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

func TestName(t *testing.T) {
	if Name != "devops" {
		t.Fatalf("Name = %q, want %q", Name, "devops")
	}
}
