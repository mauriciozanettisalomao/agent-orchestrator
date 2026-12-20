package main

import (
	"flag"
	"slices"
	"testing"
)

func TestParseInterspersed(t *testing.T) {
	for _, args := range [][]string{
		{"0.2a", "-repo", "../m"},
		{"-repo", "../m", "0.2a"},
		{"-repo=../m", "0.2a"},
	} {
		fs := flag.NewFlagSet("retry", flag.ContinueOnError)
		repo := fs.String("repo", ".", "")
		got, err := parseInterspersed(fs, args)
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		if *repo != "../m" || !slices.Equal(got, []string{"0.2a"}) {
			t.Fatalf("%q: repo=%q positional=%q", args, *repo, got)
		}
	}
}
