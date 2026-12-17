package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBatchSVGMatchesSingleAndKeepsNamesDistinct(t *testing.T) {
	root := t.TempDir()
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	evidence := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	raw, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	var contracts []string
	for _, d := range []string{"one", "two"} {
		path := filepath.Join(root, d, "same.yaml")
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		contracts = append(contracts, path)
	}
	dir := filepath.Join(root, "new", "graphs")
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", contracts[0], "--contract", contracts[1], "--evidence", evidence, "--svg-dir", dir, "--format", "json"}, &out)
	if err != nil || code != 0 {
		t.Fatalf("code %d: %v, %s", code, err, out.String())
	}
	var doc batchDocument
	if err = json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []svgManifestEntry
	if err = json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].SVG == entries[1].SVG {
		t.Fatalf("entries: %+v", entries)
	}
	for i, e := range entries {
		if e.Contract != contracts[i] || e.Evidence != evidence {
			t.Fatalf("entry: %+v", e)
		}
		single := filepath.Join(root, "single.svg")
		var sink bytes.Buffer
		c, err := Run([]string{"check", e.Contract, e.Evidence, "--svg", single}, &sink)
		if err != nil || c != 0 {
			t.Fatalf("single %d: %v", c, err)
		}
		got, err := os.ReadFile(e.SVG)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(single)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("batch SVG differs from single for %s", e.Contract)
		}
	}
	// Re-running is allowed and produces the same two named outputs.
	out.Reset()
	code, err = Run([]string{"check", "--contract", contracts[0], "--contract", contracts[1], "--evidence", evidence, "--svg-dir", dir, "--format", "json"}, &out)
	if code != 0 || err != nil {
		t.Fatalf("rerun %d %v", code, err)
	}
}

func TestBatchSVGPreflightProtectsInputsAndRejectsCollisions(t *testing.T) {
	root := t.TempDir()
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	source := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(root, "manifest.json")
	if err = os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", contract, "--evidence", input, "--svg-dir", root, "--format", "json"}, &out)
	if code != 3 || err == nil || out.Len() != 0 {
		t.Fatalf("guard: %d %v %q", code, err, out.String())
	}
	after, _ := os.ReadFile(input)
	if !bytes.Equal(raw, after) {
		t.Fatal("input overwritten")
	}
	files, _ := os.ReadDir(root)
	if len(files) != 1 {
		t.Fatalf("preflight wrote files: %v", files)
	}
	out.Reset()
	dir := filepath.Join(root, "dupes")
	code, err = Run([]string{"check", "--contract", contract, "--contract", contract, "--evidence", source, "--svg-dir", dir}, &out)
	if code != 3 || err == nil || out.Len() != 0 {
		t.Fatalf("collision: %d %v %q", code, err, out.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory created during preflight: %v", err)
	}
}

func TestBatchSVGDialectAnchorsMatchSingle(t *testing.T) {
	root := t.TempDir()
	contract := filepath.Join("..", "..", "examples", "source", "anchors.tract.yaml")
	evidence := filepath.Join("..", "..", "examples", "source", "anchors.jsonl")
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", contract, "--evidence", evidence, "--svg-dir", root, "--format", "json"}, &out)
	if err != nil || code != 0 {
		t.Fatalf("batch %d %v", code, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []svgManifestEntry
	if err = json.Unmarshal(data, &entries); err != nil || len(entries) != 1 {
		t.Fatalf("manifest %s %v", data, err)
	}
	single := filepath.Join(root, "single.svg")
	out.Reset()
	code, err = Run([]string{"check", contract, evidence, "--svg", single}, &out)
	if err != nil || code != 0 {
		t.Fatalf("single %d %v", code, err)
	}
	got, _ := os.ReadFile(entries[0].SVG)
	want, _ := os.ReadFile(single)
	if !bytes.Equal(got, want) {
		t.Fatal("dialect anchor SVG differs from single")
	}
	if !bytes.Contains(got, []byte("svc/anchored_pay.go")) {
		t.Fatal("anchor source absent")
	}
}

func TestBatchHygieneFailureCreatesNoSVG(t *testing.T) {
	root := t.TempDir()
	contract := writeFile(t, root, "c.yaml", jsonContract)
	good := writeFile(t, root, "good.jsonl", hygieneEvidence(`{"file":"src/main.go","func":"run"}`))
	bad := writeFile(t, root, "bad.jsonl", hygieneEvidence(`{"file":"/private/main.go","func":"run"}`))
	dir := filepath.Join(root, "graphs")
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", contract, "--evidence", good, "--evidence", bad, "--src-hygiene", "strict", "--svg-dir", dir, "--format", "json"}, &out)
	if code != 3 || err == nil || out.Len() != 0 {
		t.Fatalf("code %d err %v stdout %q", code, err, out.String())
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("SVG directory created: %v", err)
	}
}

func TestBatchSVGOnlyMatchedPairsAndConflictPrecedesWrites(t *testing.T) {
	root := t.TempDir()
	hello := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	order := filepath.Join("..", "..", "examples", "order.tract.yaml")
	pass := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	other := filepath.Join("..", "..", "examples", "order-all.jsonl")
	dir := filepath.Join(root, "out")
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", hello, "--contract", order, "--evidence", pass, "--evidence", other, "--svg-dir", dir, "--format", "json"}, &out)
	if err != nil {
		t.Fatalf("code %d err %v", code, err)
	}
	var doc batchDocument
	if err = json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []svgManifestEntry
	if err = json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, c := range doc.Contracts {
		for _, e := range c.Evidence {
			if e.Matched {
				count++
			}
		}
	}
	if count != 2 || len(entries) != count {
		t.Fatalf("matched %d entries %+v", count, entries)
	}
	raw, _ := os.ReadFile(pass)
	dupe := filepath.Join(root, "dupe.jsonl")
	if err = os.WriteFile(dupe, raw, 0600); err != nil {
		t.Fatal(err)
	}
	dir2 := filepath.Join(root, "no-output")
	out.Reset()
	code, err = Run([]string{"check", "--contract", hello, "--evidence", pass, "--evidence", dupe, "--svg-dir", dir2, "--format", "json"}, &out)
	if code != 3 || err == nil || out.Len() != 0 {
		t.Fatalf("conflict: %d %v %q", code, err, out.String())
	}
	if _, err = os.Stat(dir2); !os.IsNotExist(err) {
		t.Fatalf("wrote output: %v", err)
	}
}

func TestBatchSVGRejectsManifestHardlinkAndSymlinkToInput(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		t.Run(map[bool]string{false: "hardlink", true: "symlink"}[symlink], func(t *testing.T) {
			root := t.TempDir()
			contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
			evidence := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
			raw, err := os.ReadFile(evidence)
			if err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(root, "evidence.jsonl")
			if err = os.WriteFile(input, raw, 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "out")
			if err = os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(dir, "manifest.json")
			if symlink {
				err = os.Symlink(input, dest)
			} else {
				err = os.Link(input, dest)
			}
			if err != nil {
				t.Skipf("link unavailable: %v", err)
			}
			var out bytes.Buffer
			code, err := Run([]string{"check", "--contract", contract, "--evidence", input, "--svg-dir", dir, "--format", "json"}, &out)
			if code != 3 || err == nil || out.Len() != 0 {
				t.Fatalf("code %d err %v output %q", code, err, out.String())
			}
			got, err := os.ReadFile(input)
			if err != nil || !bytes.Equal(raw, got) {
				t.Fatal("input changed")
			}
			files, _ := os.ReadDir(dir)
			if len(files) != 1 {
				t.Fatalf("wrote SVG: %v", files)
			}
		})
	}
}

func TestBatchSVGProtectsLoadedDialectFiles(t *testing.T) {
	for _, target := range []string{"manifest", "svg"} {
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			outDir := filepath.Join(root, "out")
			dialectDir := filepath.Join(root, "dialects")
			if err := os.MkdirAll(dialectDir, 0755); err != nil {
				t.Fatal(err)
			}
			contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
			evidence := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
			args := []string{"check", "--contract", contract, "--evidence", evidence, "--svg-dir", outDir, "--dialect-dir", dialectDir}
			var out bytes.Buffer
			code, err := Run(args, &out)
			if code != 0 || err != nil {
				t.Fatalf("setup: %d %v", code, err)
			}
			path := filepath.Join(outDir, "manifest.json")
			if target == "svg" {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var entries []svgManifestEntry
				if err := json.Unmarshal(data, &entries); err != nil || len(entries) != 1 {
					t.Fatalf("manifest: %s %v", data, err)
				}
				path = entries[0].SVG
			}
			original := []byte("name: local\n")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path, filepath.Join(dialectDir, "local.yaml")); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			out.Reset()
			code, err = Run(args, &out)
			if code != 3 || err == nil || out.Len() != 0 {
				t.Fatalf("guard: %d %v %q", code, err, out.String())
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, original) {
				t.Fatalf("input changed: %q %v", got, err)
			}
		})
	}
}

func TestBatchSVGDirMissingValue(t *testing.T) {
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", "c", "--evidence", "e", "--svg-dir", "--show-values"}, &out)
	if code != 3 || err == nil || !strings.Contains(err.Error(), "--svg-dir requires a value") {
		t.Fatalf("got %d %v", code, err)
	}
}

func TestBatchSVGPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX umask")
	}
	if os.Getenv("TRACT_PERMISSION_HELPER") == "1" {
		root := os.Getenv("TRACT_PERMISSION_DIR")
		contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
		evidence := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
		var out bytes.Buffer
		code, err := Run([]string{"check", "--contract", contract, "--evidence", evidence, "--svg-dir", root}, &out)
		if code != 0 || err != nil {
			t.Fatalf("run: %d %v", code, err)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 2 {
			t.Fatalf("files: %v %v", entries, err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("%s: %v %v", entry.Name(), info.Mode(), err)
			}
		}
		return
	}
	root := t.TempDir()
	run := func(mask string) {
		cmd := exec.Command("sh", "-c", "umask "+mask+"; exec \"$1\" -test.run '^TestBatchSVGPermissions$'", "sh", os.Args[0])
		cmd.Env = append(os.Environ(), "TRACT_PERMISSION_HELPER=1", "TRACT_PERMISSION_DIR="+root)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v %s", err, data)
		}
	}
	run("077")
	run("022")
}

func TestBatchCheckAcceptsWhitespaceEvidenceFilename(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// A relative path consisting of a single space exercises argument parsing.
	evidence := filepath.Join(root, " ")
	if err := os.WriteFile(evidence, data, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	absoluteContract, err := filepath.Abs(filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	var out bytes.Buffer
	code, err := Run([]string{"check", "--contract", absoluteContract, "--evidence", " "}, &out)
	if code != 0 || err != nil {
		t.Fatalf("code %d: %v, %s", code, err, out.String())
	}
}
