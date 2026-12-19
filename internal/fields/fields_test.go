package fields

import (
	"errors"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestNormalize(t *testing.T) {
	ok := []struct{ field, in, want string }{
		{Rating, " 0 ", "0"}, {Rating, "5", "5"}, {Label, "purple", "Purple"},
		{Title, "  Dawn  ", "Dawn"}, {Caption, "line one\nline two", "line one\nline two"},
		{Creator, "", ""}, {Rating, "   ", ""},
		{Copyright, strings.Repeat("é", MaxRunes), strings.Repeat("é", MaxRunes)},
	}
	for _, c := range ok {
		got, err := Normalize(c.field, c.in)
		if err != nil || got != c.want {
			t.Errorf("Normalize(%s, %q) = %q, %v; want %q", c.field, c.in, got, err, c.want)
		}
	}
	bad := []struct{ field, in string }{
		{Rating, "6"}, {Rating, "-1"}, {Rating, "4.5"}, {Label, "Orange"},
		{Title, strings.Repeat("x", MaxRunes+1)}, {Caption, "bell\x07"}, {"stars", "1"},
	}
	for _, c := range bad {
		if _, err := Normalize(c.field, c.in); !errors.Is(err, ErrInvalid) {
			t.Errorf("Normalize(%s, %q) err = %v, want ErrInvalid", c.field, c.in, err)
		}
	}
}

func TestEffective(t *testing.T) {
	rows := []sqlcgen.AssetField{{Value: "2", Source: SourceEmbedded}, {Value: "5", Source: SourceUser}, {Value: "3", Source: SourceAssistant}}
	if got, _ := Effective(rows); got.Value != "5" {
		t.Errorf("effective = %q, want the user's", got.Value)
	}
	if got, _ := Effective(rows[:1]); got.Value != "2" {
		t.Errorf("effective = %q, want the embedded value alone", got.Value)
	}
	if _, ok := Effective(nil); ok {
		t.Error("no rows should have no effective value")
	}
}

func TestEmbeddedValue(t *testing.T) {
	if _, ok := embeddedValue("  "); ok {
		t.Error("blank kept")
	}
	if v, _ := embeddedValue(strings.Repeat("a", MaxRunes+10)); len([]rune(v)) != MaxRunes {
		t.Errorf("not truncated: %d", len([]rune(v)))
	}
	if v, _ := embeddedValue("-1"); v != "-1" {
		t.Errorf("a file rating of -1 must be kept, got %q", v)
	}
}

// TestRankCatalog: catalog sits between user and assistant.
func TestRankCatalog(t *testing.T) {
	order := []string{SourceUser, SourceCatalog, SourceAssistant, SourceEmbedded}
	for i := 1; i < len(order); i++ {
		if Rank(order[i-1]) >= Rank(order[i]) {
			t.Errorf("Rank(%s) = %d is not below Rank(%s) = %d", order[i-1], Rank(order[i-1]), order[i], Rank(order[i]))
		}
	}
	rows := []sqlcgen.AssetField{{Source: SourceEmbedded, Value: "1"}, {Source: SourceCatalog, Value: "5"}, {Source: SourceAssistant, Value: "3"}}
	if got, _ := Effective(rows); got.Value != "5" {
		t.Errorf("Effective = %q, want the catalog row", got.Value)
	}
}
