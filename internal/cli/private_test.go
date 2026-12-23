// Private records stay out of everything that is injected without being asked
// for: both prompt hooks and the generated agent instruction files.
package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// putPrivate stores one private record per layer, each matching the query
// "zebrafish pangolin checklist" and carrying the marker "wombat".
func putPrivate(t *testing.T, home, sensitivity, body string) {
	t.Helper()
	for layer, dir := range map[string]string{
		"rule": "rules", "project": "projects", "lesson": "lessons",
		"decision": "decisions", "handoff": "handoffs", "knowledge": "knowledge",
	} {
		scope := "global"
		if layer == "project" {
			scope = "project:alpha-project"
		}
		text := "---\nid: " + layer + ".aaaa9999\ntitle: zebrafish pangolin checklist wombat\nlayer: " + layer +
			"\nscope: " + scope + "\ntags: []\nconfidence: 1.0\ncreated: 2026-11-01\nstatus: active\nsensitivity: " +
			sensitivity + "\n---\n\n" + body + "\n"
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, dir, "private-zebrafish.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateRecordsAreNeverInjected(t *testing.T) {
	const hidden = "zebrafish pangolin checklist wombat"
	const armored = "-----BEGIN AGE ENCRYPTED FILE-----\nzebrafish pangolin checklist wombat\n-----END AGE ENCRYPTED FILE-----"
	for _, tc := range []struct{ name, sensitivity, body string }{
		{"private", "private", hidden},
		{"unknown marking", "Private", hidden},
		{"encrypted but marked internal", "internal", armored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := fixtureHome(t)
			putPrivate(t, home, tc.sensitivity, tc.body)
			for _, indexed := range []bool{false, true} {
				if indexed {
					code, out, stderr := runHome(t, home, "", "reindex")
					mustCode(t, ExitOK, code, out, stderr, "reindex")
				}
				for _, argv := range [][]string{
					{"hook", "--event", "user-prompt", "--query", "zebrafish pangolin checklist"},
					{"hook", "--event", "session-start", "--project", "alpha-project"},
					{"hook", "--event", "session-start", "--project", "alpha-project", "--query", "zebrafish pangolin checklist"},
				} {
					code, out, stderr := runHome(t, home, "", argv...)
					mustCode(t, ExitOK, code, out, stderr, argv[2])
					if strings.Contains(out, "wombat") || strings.Contains(out, "aaaa9999") {
						t.Errorf("indexed=%v %v injected a private record:\n%s", indexed, argv, out)
					}
				}
			}
			log, err := os.ReadFile(filepath.Join(home, "ops", "recall-log.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(log), "aaaa9999") {
				t.Errorf("the recall log counts a private record as injected:\n%s", log)
			}

			// The inspector shows the same picks.
			u := startUI(t, home, false, nil, "--no-open")
			u.login(u.link)
			assertSameAsHook(t, u, home, "zebrafish pangolin checklist", "")

			// Asking for it by name still works.
			code, out, stderr := runHome(t, home, "", "show", "lesson.aaaa9999")
			mustCode(t, ExitOK, code, out, stderr, "show")
			if !strings.Contains(out, "wombat") {
				t.Errorf("show lost the record:\n%s", out)
			}
		})
	}
}

// The control: the same record marked internal is injected, so the test above
// cannot pass because nothing matched.
func TestInternalTwinIsInjected(t *testing.T) {
	home := fixtureHome(t)
	putPrivate(t, home, "internal", "zebrafish pangolin checklist wombat")
	for _, argv := range [][]string{
		{"hook", "--event", "user-prompt", "--query", "zebrafish pangolin checklist"},
		{"hook", "--event", "session-start", "--project", "alpha-project"},
	} {
		code, out, stderr := runHome(t, home, "", argv...)
		mustCode(t, ExitOK, code, out, stderr, argv[2])
		if !strings.Contains(out, "wombat") {
			t.Errorf("%v did not inject the internal record:\n%s", argv, out)
		}
	}
}

// Citing a record must not split evidence items that contain commas.
func TestCiteKeepsEvidenceItems(t *testing.T) {
	home := fixtureHome(t)
	putPrivate(t, home, "internal", "zebrafish")
	path := filepath.Join(home, "lessons", "private-zebrafish.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	line := `evidence: ["run 1, run 2", "it's, fine", plain]`
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "tags: []", "tags: []\n"+line, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		code, out, stderr := runHome(t, home, "", "cite", "lesson.aaaa9999")
		mustCode(t, ExitOK, code, out, stderr, "cite")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), line+"\n") {
		t.Errorf("cite changed the evidence:\n%s", got)
	}
}
