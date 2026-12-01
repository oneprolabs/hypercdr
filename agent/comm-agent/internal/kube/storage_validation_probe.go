package kube

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

func RunStorageValidationProbe(mode, directory string) error {
	path := filepath.Join(directory, "hypercdr-storage-validation-proof")
	proof := []byte("hypercdr-storage-validation-v1\n")
	switch mode {
	case "write":
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		if _, err := file.Write(proof); err != nil {
			return err
		}
		return file.Sync()
	case "verify":
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, proof) {
			return fmt.Errorf("restored data does not match test data")
		}
		return nil
	default:
		return fmt.Errorf("unknown storage probe mode")
	}
}
