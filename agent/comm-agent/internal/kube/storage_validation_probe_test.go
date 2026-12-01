package kube

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageValidationProbeDetectsMissingAndChangedData(t *testing.T) {
	directory := t.TempDir()
	if RunStorageValidationProbe("verify", directory) == nil {
		t.Fatal("missing data accepted")
	}
	if err := RunStorageValidationProbe("write", directory); err != nil {
		t.Fatal(err)
	}
	if err := RunStorageValidationProbe("verify", directory); err != nil {
		t.Fatal(err)
	}
	if RunStorageValidationProbe("write", directory) == nil {
		t.Fatal("overwrote existing proof")
	}
	if err := os.WriteFile(filepath.Join(directory, "hypercdr-storage-validation-proof"), []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	if RunStorageValidationProbe("verify", directory) == nil {
		t.Fatal("corrupt data accepted")
	}
	if RunStorageValidationProbe("unknown", directory) == nil {
		t.Fatal("unknown operation accepted")
	}
}
