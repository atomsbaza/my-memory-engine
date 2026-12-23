package codec

import (
	"reflect"
	"strings"
	"testing"
)

// Every value must read back exactly as it was written, whatever separators
// and quotes it holds: a rewrite must never change a record's lists.
func TestDumpFront_ListItemsSurviveARewrite(t *testing.T) {
	for _, items := range [][]string{
		{"a, b", "c"},
		{"run 1, run 2, run 3"},
		{",", "x,"},
		{"it's, here", "next"},
		{"it's", "next"},
		{`say "a, b" now`, "next"},
		{`5" screen, wide`, "next"},
		{`5" screen`, "it's"},
		{`it's a 5" screen, wide`, "next"},
		{`it's 5"`, `"quoted"`, "'single'"},
		{`"`, "'", `"'`, `'"`},
		{"[a, b]", "]", "["},
		{"plain", "with: colon, comma", "# hash, comma", "- dash, comma"},
	} {
		for _, key := range []string{"evidence", "supersedes", "custom"} { // list, known scalar, unknown key
			text := DumpFront(Frontmatter{"id": "lesson.1", key: items, "status": "active"}) + "\nbody"
			front, body, err := ParseFront(text)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(front[key], items) || front["id"] != "lesson.1" || front["status"] != "active" {
				t.Errorf("%s %q read back as %q\n%s", key, items, front[key], text)
			}
			if strings.TrimSpace(body) != "body" {
				t.Errorf("%s %q changed the body: %q", key, items, body)
			}
			if again := DumpFront(front); again != strings.TrimSuffix(text, "\nbody") {
				t.Errorf("%s %q is not stable:\n%s\n%s", key, items, text, again)
			}
		}
	}
}

func TestDumpFront_BracketedScalarStaysAScalar(t *testing.T) {
	for _, title := range []string{"[WIP] codec [draft]", "[a, b]", "[]"} {
		front, _, err := ParseFront(DumpFront(Frontmatter{"id": "lesson.1", "title": title}) + "\n")
		if err != nil {
			t.Fatal(err)
		}
		if front["title"] != title {
			t.Errorf("title %q read back as %#v", title, front["title"])
		}
	}
}

// Values that never needed care keep their exact bytes, so an upgrade does
// not rewrite the whole store.
func TestDumpFront_PlainListsKeepTheirBytes(t *testing.T) {
	out := DumpFront(Frontmatter{"tags": []string{"a", "b c"}, "evidence": []string{"x: y", `the "z" run`}})
	for _, want := range []string{"tags: [a, b c]\n", `evidence: ["x: y", the "z" run]` + "\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

// A list or an empty field may be the last one before the closing fence.
func TestParseFront_ClosesAfterAnOpenList(t *testing.T) {
	for text, want := range map[string]Frontmatter{
		"---\nid: a\nmore:\n  - x\n  - y\n---\nbody": {"id": "a", "more": []string{"x", "y"}},
		"---\nid: a\nmore:\n---\nbody":               {"id": "a", "more": []string{}},
	} {
		front, body, err := ParseFront(text)
		if err != nil || body != "body" || !reflect.DeepEqual(front, want) {
			t.Errorf("%q = %q, %q, %v", text, front, body, err)
		}
	}
}
