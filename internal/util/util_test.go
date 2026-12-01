package util

import "testing"

func TestFirstNonEmptyTreatsBlankAsEmpty(t *testing.T) {
	if got := FirstNonEmpty("   ", "", "x"); got != "x" {
		t.Fatalf("got %q", got)
	}
	if got := FirstNonEmpty("  a  "); got != "  a  " {
		t.Fatalf("不该改动原值: %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("abcdef", 3); got != "abc…" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("ab", 3); got != "ab" {
		t.Fatalf("got %q", got)
	}
}
