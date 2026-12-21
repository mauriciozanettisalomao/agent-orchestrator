package gitcli

import (
	"slices"
	"testing"
)

func TestParsePorcelain(t *testing.T) {
	out := " M core/usage.go\x00?? deploy/helm/app/Chart.yaml\x00R  new.go\x00old.go\x00D  gone.go\x00"
	got := parsePorcelain(out)
	want := []string{"core/usage.go", "deploy/helm/app/Chart.yaml", "new.go", "old.go", "gone.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := parsePorcelain(""); len(got) != 0 {
		t.Fatalf("empty status gave %v", got)
	}
}
