package ui

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestParseBoolQuery_PlainQueriesStayRanked(t *testing.T) {
	for _, q := range []string{"phone call live voice", "peer-key and secret", "a - b"} {
		bq, err := parseBoolQuery(q, false)
		if err != nil || bq != nil {
			t.Errorf("%q: got %v, %v; want nil (plain ranked query)", q, bq, err)
		}
	}
}

func TestBoolQuery_Matches(t *testing.T) {
	const doc = "Federation peer key rotation. The peer key is sealed; see the Storage Spec."
	for _, tc := range []struct {
		q        string
		allWords bool
		want     bool
	}{
		{"peer AND key", false, true},
		{"peer AND missing", false, false},
		{"peer OR missing", false, true},
		{"peer NOT sealed", false, false}, // implicit AND with NOT
		{"peer -missing", false, true},    // "-word" is NOT
		{`"peer key"`, false, true},       // phrase, words in a row
		{`"key peer"`, false, false},      // phrase order matters
		{`"storage spec"`, false, true},   // case-insensitive
		{"(missing OR rotation) AND sealed", false, true},
		{"missing OR rotation AND absent", false, false}, // AND binds tighter than OR
		{"NOT NOT peer", false, true},
		{"peer missing", true, false}, // all words
		{"peer sealed", true, true},
		{"pee", true, false},     // whole words only: no prefix match
		{"peer-key", true, true}, // hyphenated word reads as a phrase
	} {
		bq, err := parseBoolQuery(tc.q, tc.allWords)
		if err != nil {
			t.Fatalf("%q: %v", tc.q, err)
		}
		if bq == nil {
			t.Fatalf("%q: parsed as a plain query", tc.q)
		}
		if got := bq.matches(doc); got != tc.want {
			t.Errorf("%q (all=%v) matches = %v, want %v", tc.q, tc.allWords, got, tc.want)
		}
	}
}

func TestBoolQuery_SearchTermsSkipNegatedTerms(t *testing.T) {
	bq, err := parseBoolQuery(`peer AND ("key rotation" OR peer) NOT secret -(test NOT keep)`, false)
	if err != nil {
		t.Fatal(err)
	}
	// "keep" sits under two NOTs, so it is positive again.
	want := []string{"peer", "key", "rotation", "keep"}
	if got := bq.searchTerms(); !reflect.DeepEqual(got, want) {
		t.Errorf("searchTerms = %v, want %v", got, want)
	}
}

func TestParseBoolQuery_RejectsMalformedQueries(t *testing.T) {
	for q, want := range map[string]string{
		"peer AND":          "ends where a term was expected",
		"(peer OR key":      "missing closing parenthesis",
		"peer) key":         `unexpected ")"`,
		"OR peer":           `unexpected "OR"`,
		"NOT secret":        "at least one term that is not negated",
		"-secret -password": "at least one term that is not negated",
		`peer AND "!!"`:     "no letters or digits",
		"()":                `unexpected ")"`,
	} {
		_, err := parseBoolQuery(q, false)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want it to mention %q", q, err, want)
		}
	}
}

func TestScoreStrength(t *testing.T) {
	for _, tc := range []struct{ score, best, worst, want float64 }{
		{0.0164, 0.0164, 0.0156, 1},   // best hit
		{0.0156, 0.0164, 0.0156, 0},   // weakest hit
		{0.0160, 0.0164, 0.0156, 0.5}, // bunched hybrid scores still spread out
		{0.37, 0.37, 0.37, 1},         // a single hit, or all equal
		{-1, 2, 0, 0},                 // clamped below
		{3, 2, 0, 1},                  // clamped above
	} {
		if got := scoreStrength(tc.score, tc.best, tc.worst); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("scoreStrength(%v, %v, %v) = %v, want %v", tc.score, tc.best, tc.worst, got, tc.want)
		}
	}
}
