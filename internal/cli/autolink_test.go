package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIAddAutoLinkAndLinksGraph(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()
	run := func(args ...string) (int, string) {
		var out, errBuf bytes.Buffer
		code := Main(append([]string{"--home", home}, args...), &out, &errBuf)
		return code, out.String() + errBuf.String()
	}
	writeBody := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if code, out := run("init"); code != ExitOK {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	f1 := writeBody("n1.md", "alpha bravo charlie delta echo")
	code, out1 := run("add", "--no-commit", "--layer", "lesson", "--scope", "global", "--file", f1)
	if code != ExitOK {
		t.Fatalf("add 1 failed (%d): %s", code, out1)
	}
	id1 := strings.Fields(out1)[0]

	f2 := writeBody("n2.md", "alpha bravo charlie foxtrot")
	code, out2 := run("add", "--no-commit", "--auto-link", "--layer", "lesson", "--scope", "global", "--file", f2)
	if code != ExitOK || !strings.Contains(out2, "related="+id1) {
		t.Fatalf("add --auto-link expected related=%s (%d): %s", id1, code, out2)
	}
	id2 := strings.Fields(out2)[0]

	if code, lout := run("links", id2); code != ExitOK || !strings.Contains(lout, "related") || !strings.Contains(lout, id1) {
		t.Fatalf("links %s expected related edge to %s (%d): %s", id2, id1, code, lout)
	}

	if code, gout := run("graph", "--format", "json", "-o", "-"); code != ExitOK || !strings.Contains(gout, `"kind": "related"`) {
		t.Fatalf("graph json expected kind=related (%d): %s", code, gout)
	}

	if code, vout := run("verify"); code != ExitOK {
		t.Fatalf("verify failed (%d): %s", code, vout)
	}
}

func TestCLIMaintainAutoLinkDryRunAndApply(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()
	run := func(args ...string) (int, string) {
		var out, errBuf bytes.Buffer
		code := Main(append([]string{"--home", home}, args...), &out, &errBuf)
		return code, out.String() + errBuf.String()
	}
	writeBody := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if code, out := run("init"); code != ExitOK {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	if code, out := run("add", "--no-commit", "--layer", "lesson", "--scope", "global", "--file", writeBody("m1.md", "alpha bravo charlie delta echo")); code != ExitOK {
		t.Fatalf("add 1 failed (%d): %s", code, out)
	}
	if code, out := run("add", "--no-commit", "--layer", "lesson", "--scope", "global", "--file", writeBody("m2.md", "alpha bravo charlie foxtrot")); code != ExitOK {
		t.Fatalf("add 2 failed (%d): %s", code, out)
	}

	code, dryOut := run("maintain", "--dry-run", "--json")
	if code != ExitOK {
		t.Fatalf("maintain --dry-run failed (%d): %s", code, dryOut)
	}
	var dryRep maintainReport
	if err := json.Unmarshal([]byte(dryOut), &dryRep); err != nil {
		t.Fatalf("unmarshal dryOut: %v\n%s", err, dryOut)
	}
	if dryRep.AutoLinkCandidates == 0 || dryRep.AutoLinked != 0 {
		t.Fatalf("expected auto_link_candidates>0 and auto_linked=0 on dry-run, got %+v", dryRep)
	}

	code, applyOut := run("maintain", "--json")
	if code != ExitOK {
		t.Fatalf("maintain apply failed (%d): %s", code, applyOut)
	}
	var applyRep maintainReport
	if err := json.Unmarshal([]byte(applyOut), &applyRep); err != nil {
		t.Fatalf("unmarshal applyOut: %v\n%s", err, applyOut)
	}
	if applyRep.AutoLinked == 0 {
		t.Fatalf("expected auto_linked>0 on apply, got %+v", applyRep)
	}

	code, againOut := run("maintain", "--json")
	if code != ExitOK {
		t.Fatalf("maintain second run failed (%d): %s", code, againOut)
	}
	var againRep maintainReport
	if err := json.Unmarshal([]byte(againOut), &againRep); err != nil {
		t.Fatalf("unmarshal againOut: %v\n%s", err, againOut)
	}
	if againRep.AutoLinked != 0 || againRep.AutoLinkCandidates != 0 {
		t.Fatalf("expected idempotent second maintain, got %+v", againRep)
	}
}
