package modeladvice

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shippedDigest is the digest of the advice list this release ships. It was
// produced independently, by the Python recipe written up in
// docs/installer-model-advice.md:
//
//	json.dumps(obj, sort_keys=True, indent=2, ensure_ascii=False) + "\n"
//
// If this test fails, the canonical form has stopped being the form a reader
// without Albireo tooling can reproduce.
const shippedDigest = "5ec7992de076114aae3c9aa7aa83fa2df9aa934028aa515fd214cce3e203ecbc"

func TestCanonicalFormGolden(t *testing.T) {
	// Decode through the package so numbers stay textual, as the real path does.
	decoded, err := DecodeValue([]byte(`{"b":1,"a":[1,2,{"z":"—","y":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Canonicalize(decoded)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": [\n    1,\n    2,\n    {\n      \"y\": true,\n      \"z\": \"—\"\n    }\n  ],\n  \"b\": 1\n}\n"
	if string(got) != want {
		t.Errorf("canonical form is\n%s\nwant\n%s", got, want)
	}
}

// The same values, spelled differently, must hash the same: canonical form is
// about the values, the file is only the way they are written down. (The digest
// itself is still taken over the file's bytes — see TestShippedListIsSealed.)
func TestCanonicalizeIgnoresFormatting(t *testing.T) {
	pretty := []byte("{\n  \"a\": 1,\n  \"b\": [\n    \"x\",\n    \"y\"\n  ]\n}\n")
	compact := []byte(`{"b":["x","y"],"a":1}`)
	withSpace := []byte("  {\"b\": [\"x\", \"y\"], \"a\": 1}\n")

	var canon []byte
	for name, in := range map[string][]byte{"pretty": pretty, "compact": compact, "spaces": withSpace} {
		v, err := DecodeValue(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := Canonicalize(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if canon == nil {
			canon = got
			continue
		}
		if string(got) != string(canon) {
			t.Errorf("%s spells the same values as %q, got %q", name, canon, got)
		}
	}
}

// A float would make the digest depend on a language's float formatter, which
// is exactly what the format forbids.
func TestCanonicalizeRejectsFloats(t *testing.T) {
	for _, in := range []string{`{"a":1.5}`, `{"a":1e3}`, `{"a":-0.0}`} {
		v, err := DecodeValue([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Canonicalize(v); err == nil {
			t.Errorf("%s was accepted; canonical form allows integers only", in)
		} else if !strings.Contains(err.Error(), "integer") {
			t.Errorf("%s: error %q does not say the number must be an integer", in, err)
		}
	}
}

func TestDecodeValueRejectsJunk(t *testing.T) {
	for name, in := range map[string][]byte{
		"trailing content": []byte(`{"a":1} {"b":2}`),
		"not utf-8":        {0xff, 0xfe, '{', '}'},
		"empty":            nil,
	} {
		if _, err := DecodeValue(in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestCanonicalFormBytesDetectsReformatting(t *testing.T) {
	data := readList(t)
	canonical, ok, err := CanonicalFormBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("the shipped list is not in canonical form")
	}
	if string(canonical) != string(data) {
		t.Fatal("canonical rendering differs from the file it was made from")
	}

	// One extra space is enough: the digest is over bytes.
	reformatted := append([]byte{}, data...)
	reformatted = append(reformatted, ' ')
	if _, ok, err := CanonicalFormBytes(reformatted); err != nil || ok {
		t.Errorf("a reformatted list was accepted (ok=%v, err=%v)", ok, err)
	}
}

func TestShippedListIsSealed(t *testing.T) {
	data := readList(t)
	if got := Digest(data); got != shippedDigest {
		t.Errorf("shipped list hashes to %s, want %s (the value the Python recipe produces)", got, shippedDigest)
	}
	l, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if PinnedDigest != "sha256:"+shippedDigest {
		t.Errorf("PinnedDigest is %q, want the shipped digest — the pin must be regenerated with `advice seed`", PinnedDigest)
	}
	if PinnedListVersion != l.ListVersion || PinnedReleased != l.Released {
		t.Errorf("the pin records %s dated %s, the list says %s dated %s",
			PinnedListVersion, PinnedReleased, l.ListVersion, l.Released)
	}
	manifest, err := os.ReadFile(filepath.Join(moduleDir(), ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(strings.TrimSpace(string(manifest)))[0]; got != shippedDigest {
		t.Errorf("the manifest records %s, want %s", got, shippedDigest)
	}
}

func TestLoadAndVerify(t *testing.T) {
	path := filepath.Join(moduleDir(), ListFile)
	if err := VerifyDigests(path, readList(t)); err != nil {
		t.Fatalf("the shipped list does not verify: %v", err)
	}
	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Models) != 5 {
		t.Errorf("the shipped list carries %d models, want 5", len(l.Models))
	}
	if l.ListVersion != PinnedListVersion || l.Released != PinnedReleased {
		t.Errorf("list %s dated %s does not match the pin %s dated %s", l.ListVersion, l.Released, PinnedListVersion, PinnedReleased)
	}
}

// An edited list is caught even when the manifest beside it is rewritten to
// match: that is the whole reason the digest is compiled in.
func TestLoadCatchesEditedListAndRewrittenManifest(t *testing.T) {
	dir := t.TempDir()
	data := readList(t)
	edited := []byte(strings.Replace(string(data), `"value": 65`, `"value": 80`, 1))
	if string(edited) == string(data) {
		t.Fatal("the edit did not change the list; the test is not testing anything")
	}
	listPath := filepath.Join(dir, ListFile)
	write(t, listPath, edited)
	write(t, filepath.Join(dir, ManifestFile), []byte(Digest(edited)+"  "+ListFile+"\n"))

	err := VerifyDigests(listPath, edited)
	var de *DigestError
	if !errors.As(err, &de) {
		t.Fatalf("an edited list with a matching manifest verified (err=%v); the pin should refuse it", err)
	}
	if !strings.Contains(de.Where, "pin") {
		t.Errorf("the refusal blames %q, want the client pin", de.Where)
	}
	if de.Got == de.Want {
		t.Error("the refusal records the same digest twice")
	}
}

func TestLoadCatchesStaleManifest(t *testing.T) {
	dir := t.TempDir()
	data := readList(t)
	edited := []byte(strings.Replace(string(data), `"value": 65`, `"value": 80`, 1))
	listPath := filepath.Join(dir, ListFile)
	write(t, listPath, edited)
	write(t, filepath.Join(dir, ManifestFile), []byte(Digest(data)+"  "+ListFile+"\n")) // the old manifest

	err := VerifyDigests(listPath, edited)
	var de *DigestError
	if !errors.As(err, &de) {
		t.Fatalf("a list whose manifest is stale verified (err=%v)", err)
	}
	if !strings.Contains(de.Where, "manifest") {
		t.Errorf("the refusal blames %q, want the manifest", de.Where)
	}
}

func TestLoadRefusesReformattedAndMissingFiles(t *testing.T) {
	dir := t.TempDir()
	data := readList(t)
	listPath := filepath.Join(dir, ListFile)
	write(t, listPath, append(append([]byte{}, data...), '\n')) // one blank line
	write(t, filepath.Join(dir, ManifestFile), []byte(Digest(data)+"  "+ListFile+"\n"))
	if err := VerifyDigests(listPath, append(append([]byte{}, data...), '\n')); !errors.Is(err, ErrNotCanonical) {
		t.Errorf("a reformatted list: err=%v, want ErrNotCanonical", err)
	}

	if _, err := Load(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("a missing list was accepted")
	}
	// A list with no manifest beside it cannot be verified, and says so.
	only := filepath.Join(t.TempDir(), ListFile)
	write(t, only, data)
	if _, err := Load(only); err == nil || !strings.Contains(err.Error(), ManifestFile) {
		t.Errorf("a list without its manifest: err=%v, want a complaint naming %s", err, ManifestFile)
	}
}

func TestReadManifestRejectsJunk(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":           "",
		"hash only":       shippedDigest + "\n",
		"extra field":     shippedDigest + "  " + ListFile + "  trailing\n",
		"wrong file":      shippedDigest + "  other.json\n",
		"two digests":     shippedDigest + "  " + ListFile + "\n" + shippedDigest + "  " + ListFile + "\n",
		"not a sha256":    "deadbeef  " + ListFile + "\n",
		"not hexadecimal": strings.Repeat("z", 64) + "  " + ListFile + "\n",
	} {
		if _, err := readManifest([]byte(raw), ManifestFile, ListFile); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// The asterisk form `sha256sum --binary` writes is accepted.
	if _, err := readManifest([]byte(shippedDigest+" *"+ListFile+"\n"), ManifestFile, ListFile); err != nil {
		t.Errorf("the binary-mode manifest form was refused: %v", err)
	}
}

// The embedded copy is the one that survives an installed machine's files being
// rewritten, so it has to pass the same checks the on-disk copy does.
func TestEmbeddedMatchesPin(t *testing.T) {
	l, err := Embedded()
	if err != nil {
		t.Fatalf("the compiled-in list does not verify: %v", err)
	}
	if got := Digest(EmbeddedBytes()); got != shippedDigest {
		t.Errorf("the compiled-in list hashes to %s, want %s", got, shippedDigest)
	}
	if len(l.Models) != 5 {
		t.Errorf("the compiled-in list carries %d models, want 5", len(l.Models))
	}
}

func readList(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(moduleDir(), ListFile))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// moduleDir is the directory the package's files live in, whatever the test's
// working directory is.
func moduleDir() string { return "." }

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDigestIsSha256(t *testing.T) {
	sum := sha256.Sum256([]byte("albireo"))
	if want := hex.EncodeToString(sum[:]); Digest([]byte("albireo")) != want {
		t.Errorf("Digest is not sha256: got %s, want %s", Digest([]byte("albireo")), want)
	}
}
