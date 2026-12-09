package queryexec

import (
	"strings"
	"testing"
)

// [REQ-593] A saved query names its values :name; they become placeholders in the order they first appear, a name used twice is one
// placeholder, and a colon in a string, a comment, a quoted name or a cast is no value.
func TestNamedValuesBecomePlaceholders(t *testing.T) {
	cast := func(n string) string {
		if n == "n" {
			return "bigint"
		}
		return ""
	}
	got, problems := ParseNamed(`SELECT a::text, ':x' AS s, ":y" FROM t /* :z */ WHERE a = :name AND b = :n OR c = :name -- :w`, cast)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if want := `SELECT a::text, ':x' AS s, ":y" FROM t /* :z */ WHERE a = $1 AND b = $2::bigint OR c = $1 -- :w`; got.SQL != want {
		t.Errorf("got  %s\nwant %s", got.SQL, want)
	}
	if strings.Join(got.Names, ",") != "name,n" {
		t.Errorf("names %v", got.Names)
	}
	if _, problems = ParseNamed(`SELECT 1 WHERE a = $1`, cast); len(problems) != 1 || problems[0].Offset != 19 {
		t.Errorf("a placeholder of the database: %v", problems)
	}
	if _, problems = ParseNamed(`SELECT 'not closed`, cast); len(problems) != 1 {
		t.Errorf("a text that cannot be cut: %v", problems)
	}
}

// [REQ-592] SELECT * and name.* are found; count(*) and a product are not.
func TestStarProblems(t *testing.T) {
	for sql, want := range map[string]int{
		"SELECT * FROM t": 1, "SELECT a, * FROM t": 1, "SELECT DISTINCT * FROM t": 1, "SELECT t.* FROM t": 1,
		"SELECT count(*) FROM t": 0, "SELECT a * b FROM t": 0, "SELECT a, b FROM t": 0,
	} {
		if got := len(StarProblems(sql)); got != want {
			t.Errorf("%s: %d, want %d", sql, got, want)
		}
	}
}
