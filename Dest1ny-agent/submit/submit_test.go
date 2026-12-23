package submit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSubmitterRoundTrip(t *testing.T) {
	dir := t.TempDir()
	f := FileSubmitter{Destination: filepath.Join(dir, "out")}
	ctx := context.Background()

	payload := []byte("flag{abc123}")
	receipt, err := f.Submit(ctx, payload)
	if err != nil {
		t.Fatal(err)
	}
	if receipt == "" {
		t.Fatal("empty receipt")
	}

	// Verify must confirm the landed bytes by digest.
	ok, err := f.Verify(ctx, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("verify failed for a just-submitted payload")
	}
}

func TestFileSubmitterVerifyRejectsTamper(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out")
	f := FileSubmitter{Destination: path}
	ctx := context.Background()

	receipt, err := f.Submit(ctx, []byte("original"))
	if err != nil {
		t.Fatal(err)
	}
	// Tamper with the destination: the digest no longer matches -> not landed.
	if err := os.WriteFile(path, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, _ := f.Verify(ctx, receipt)
	if ok {
		t.Fatal("verify must reject a tampered destination")
	}
}

func TestFileSubmitterVerifyMissing(t *testing.T) {
	dir := t.TempDir()
	f := FileSubmitter{Destination: filepath.Join(dir, "nonexistent")}
	ctx := context.Background()

	receipt, err := f.Submit(ctx, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	// Remove the destination; verify must report "not landed", not error.
	_ = os.Remove(filepath.Join(dir, "nonexistent"))
	ok, err := f.Verify(ctx, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("verify must report missing destination as not-landed")
	}
}

func TestParseFileReceipt(t *testing.T) {
	path, sum, err := parseFileReceipt("file:/tmp/a/b.txt:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if path != "/tmp/a/b.txt" || sum != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("parsed (%q, %q)", path, sum)
	}
	if _, _, err := parseFileReceipt("not-a-file-receipt"); err == nil {
		t.Fatal("expected error for malformed receipt")
	}
}

func TestSpaceInPathAndWrongDestination(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := FileSubmitter{Destination: filepath.Join(dir, "a b.txt")}
	receipt, err := f.Submit(ctx, []byte("ok"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.Verify(ctx, receipt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := (FileSubmitter{Destination: filepath.Join(dir, "other.txt")}).Verify(ctx, receipt); err == nil || ok {
		t.Fatal("accepted wrong destination")
	}
}

type legacySubmitter struct{}

func (legacySubmitter) Submit(context.Context, []byte) (string, error) { return "receipt", nil }
func (legacySubmitter) Verify(context.Context, string) (bool, error)   { return false, nil }
func TestAutomaticRetryRequiresExplicitAdapterCapability(t *testing.T) {
	if CanRetry(legacySubmitter{}) {
		t.Fatal("unclassified adapter was allowed automatic retry")
	}
	if !CanRetry(FileSubmitter{}) {
		t.Fatal("idempotent file adapter was not recognized")
	}
}
