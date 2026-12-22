// The frozen contract: every example in testdata/contract.json must have the
// same keys and JSON types as the real answer from a synthetic home.
package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/atomsbaza/my-memory-engine/internal/domain"
)

// dynamicKeys are objects keyed by data; only their value types are fixed.
var dynamicKeys = map[string]bool{"layer": true, "scope": true, "source": true, "status": true, "by_agent": true, "front": true}

func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	}
	return "object"
}

// compare checks got against the example want. An example array describes its
// elements with its first one (every element of items keeps its own shape).
func compare(t *testing.T, path, key string, want, got any) {
	t.Helper()
	if jsonKind(want) != jsonKind(got) {
		t.Errorf("%s: %s, contract has %s", path, jsonKind(got), jsonKind(want))
		return
	}
	switch w := want.(type) {
	case []any:
		g := got.([]any)
		if len(w) == 0 {
			return
		}
		if len(g) == 0 && key != "tags" { // a record may have no tags
			t.Errorf("%s: empty, nothing to compare with the example", path)
		}
		for i := range g {
			compare(t, fmt.Sprintf("%s[%d]", path, i), key, w[0], g[i])
		}
	case map[string]any:
		g := got.(map[string]any)
		// "status" and "scope" are also facet names; a facet is an object.
		if dynamicKeys[key] {
			var sample any
			for _, v := range w {
				sample = v
				break
			}
			if len(w) > 0 && len(g) == 0 {
				t.Errorf("%s: empty object", path)
			}
			if key != "front" { // front values are whatever the record holds
				for k, v := range g {
					compare(t, path+"."+k, "", sample, v)
				}
			}
			return
		}
		keys := func(m map[string]any) []string {
			var out []string
			for k := range m {
				out = append(out, k)
			}
			slices.Sort(out)
			return out
		}
		if !slices.Equal(keys(w), keys(g)) {
			t.Errorf("%s: keys %v, contract has %v", path, keys(g), keys(w))
			return
		}
		for k := range w {
			compare(t, path+"."+k, k, w[k], g[k])
		}
	}
}

func TestContract(t *testing.T) {
	data, err := os.ReadFile("testdata/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract map[string]any
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}

	home := testHome(t)
	put(t, home, "lessons/suite.md", readFile(t, home, "lessons/suite.md")+"\n")
	git(t, home, "commit", "-q", "-am", "cite(global): "+idBusy)
	if err := domain.ReindexRoot(home); err != nil {
		t.Fatal(err)
	}
	s := start(t, home)

	got := map[string]any{}
	link, err := s.NewLink()
	if err != nil {
		t.Fatal(err)
	}
	session := s.raw("POST", "/api/session", `{"code":"`+link[len(s.base+"/#code="):]+`"}`,
		map[string]string{"Content-Type": "application/json"})
	got["POST /api/session"] = session.json(t)
	got["GET /api/inbox"] = s.ok("GET", "/api/inbox", "")
	got["GET /api/records"] = s.ok("GET", "/api/records?status=all", "")
	got["GET /api/records/{id}"] = s.ok("GET", "/api/records/"+idBusy, "")
	got["GET /api/records/{id}/history"] = s.ok("GET", "/api/records/"+idBusy+"/history", "")
	got["POST /api/records/{id}/reveal"] = s.ok("POST", "/api/records/"+idPrivate+"/reveal", "")
	got["POST /api/recall"] = s.ok("POST", "/api/recall", `{"prompt":"run the test suite before commit auth","scope":""}`)
	got["GET /api/sessions"] = s.ok("GET", "/api/sessions", "")
	got["POST /api/records/{id}/action"] = s.action(idExpired, `{"action":"archive"}`)
	got["GET /api/status"] = s.ok("GET", "/api/status", "")
	got["POST /api/undo"] = s.ok("POST", "/api/undo", "")
	got["error"] = s.call("GET", "/api/records/lesson.ffffffff", "").json(t)

	for name, want := range contract {
		real, ok := got[name]
		if !ok {
			t.Errorf("contract entry %q is not exercised", name)
			continue
		}
		t.Run(name, func(t *testing.T) { compare(t, name, "", want, real) })
	}
	if len(got) != len(contract) {
		t.Errorf("exercised %d entries, contract has %d", len(got), len(contract))
	}
}
