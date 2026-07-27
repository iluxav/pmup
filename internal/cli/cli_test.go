package cli

import (
	"flag"
	"testing"
)

func newTestFS() (*flag.FlagSet, *int) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	s := fs.Int("s", -1, "")
	return fs, s
}

func TestParseNameAndFlagsBothOrders(t *testing.T) {
	for _, args := range [][]string{{"api", "-s", "4"}, {"-s", "4", "api"}} {
		fs, s := newTestFS()
		name, err := parseNameAndFlags(fs, args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if name != "api" || *s != 4 {
			t.Errorf("%v: name=%q s=%d, want api 4", args, name, *s)
		}
	}
}

func TestParseNameAndFlagsRejectsTrailingPositionals(t *testing.T) {
	// `pmup up api 4` is the natural typo for scale — it must fail
	// loudly, not silently ignore the 4 (AGENTS.md: fail loudly).
	for _, args := range [][]string{{"api", "4"}, {"api", "extra", "-s", "4"}} {
		fs, _ := newTestFS()
		if _, err := parseNameAndFlags(fs, args); err == nil {
			t.Errorf("%v: got nil, want error about extra argument", args)
		}
	}
}

func TestParseIntRejectsGarbage(t *testing.T) {
	if _, err := parseInt("4x"); err == nil {
		t.Error(`parseInt("4x"): got nil, want error`)
	}
	if n, err := parseInt("42"); err != nil || n != 42 {
		t.Errorf("parseInt(42) = %d, %v", n, err)
	}
}
