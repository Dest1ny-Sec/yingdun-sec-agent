// Package submit owns the external submission and its receipt-verification
// closed loop. This is the piece yingdun never had (its "submit" is just a
// vuln write to its own Go backend); for a benchmark we must prove, not
// merely claim, that a submission landed exactly once.
//
// The engine (core.Engine) already enforces the lifecycle: a submit phase
// that reports "submitted" MUST return a non-empty Receipt, and any crash
// after a submit re-enters via "reconcile" — never a blind re-submit. This
// package provides the concrete Submitter the verify/submit phases drive.
package submit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Submitter performs one external submission and returns a receipt that can
// later be re-checked to prove it actually landed. Implementations must be
// idempotent-safe: called twice with the same payload, they must not corrupt
// the destination (the engine's reconcile guard backs this up).
type Submitter interface {
	Submit(ctx context.Context, payload []byte) (receipt string, err error)
	// Verify checks whether a prior submission (identified by its receipt)
	// actually landed at the destination. False with nil error must mean authoritative
	// absence of the accepted result; unknown outcomes must return an error.
	Verify(ctx context.Context, receipt string) (bool, error)
}

// FileSubmitter writes the payload to a destination file and returns a
// receipt = "file:<path>:<sha256>". It is the M5 default: a concrete,
// re-checkable submission target that exercises the full receipt loop
// without a network. A benchmark adapter swaps in an HTTP/API submitter
// with the same interface.
type FileSubmitter struct {
	// Destination is the file path (or directory: the payload basename is
	// appended). Default: "." (write <hash>.txt into cwd).
	Destination string
}

// Submit writes payload atomically and returns a receipt carrying the exact
// path and content digest, so Verify can re-read and compare without
// trusting the submit-side claim.
func (f FileSubmitter) Submit(ctx context.Context, payload []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path := f.dest()
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		path = filepath.Join(path, "delivery.txt")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// Atomic write: temp + rename, so a crash never leaves a half-written
	// submission that Verify would then misjudge.
	if err := writeFileAtomic(path, payload); err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("file:%s:%s", path, hex.EncodeToString(sum[:])), nil
}

// Verify re-reads the destination named by the receipt and compares its
// content digest. It returns true only when the bytes actually match —
// receipt truth is derived from the destination, never the submit path.
func (f FileSubmitter) Verify(ctx context.Context, receipt string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	path, wantSum, err := parseFileReceipt(receipt)
	if err != nil {
		return false, err
	}
	expected := f.dest()
	if info, e := os.Stat(expected); e == nil && info.IsDir() {
		expected = filepath.Join(expected, "delivery.txt")
	}
	expected, e := filepath.Abs(expected)
	if e != nil {
		return false, e
	}
	actual, e := filepath.Abs(path)
	if e != nil {
		return false, e
	}
	if actual != expected {
		return false, errors.New("receipt destination mismatch")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil // not landed
		}
		return false, err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]) == wantSum, nil
}

func (f FileSubmitter) dest() string {
	if f.Destination == "" {
		return "."
	}
	return f.Destination
}

func parseFileReceipt(receipt string) (path, sum string, err error) {
	rest, ok := strings.CutPrefix(receipt, "file:")
	if !ok {
		return "", "", errors.New("invalid file receipt prefix")
	}

	// rest = "<path>:<sha256>"; split on the last colon (paths may contain
	// colons on some platforms, so split from the right).
	i := lastColon(rest)
	if i < 0 {
		return "", "", fmt.Errorf("invalid file receipt %q", receipt)
	}
	if sum, e := hex.DecodeString(rest[i+1:]); e != nil || len(sum) != sha256.Size {
		return "", "", errors.New("invalid receipt digest")
	}
	return rest[:i], rest[i+1:], nil
}

func lastColon(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return i
		}
	}
	return -1
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".submit-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// RetrySafe is an explicit adapter capability. Absence means no automatic workflow retry.
// It must cover an ambiguous successful request, not only errors known to occur before I/O.
type RetrySafe interface{ RetrySafe() bool }

func CanRetry(s Submitter) bool       { capability, ok := s.(RetrySafe); return ok && capability.RetrySafe() }
func (FileSubmitter) RetrySafe() bool { return true }

type RejectedCandidate interface {
	error
	RevisionFeedback() string
}
