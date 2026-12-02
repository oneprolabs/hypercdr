package kube

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

func TestLiveIsolatedStorageValidation(t *testing.T) {
	if os.Getenv("HYPERCDR_RUN_STORAGE_VALIDATION_TEST") != "1" {
		t.Skip("requires explicit isolated storage test opt-in")
	}
	config, err := clientcmd.BuildConfigFromFlags("", os.Getenv("HYPERCDR_STORAGE_TEST_KUBECONFIG"))
	if err != nil || (config.Host != "https://192.168.7.123:6443" && config.Host != "https://192.168.7.129:6443") {
		t.Fatal("storage acceptance restricted to 123 or 129")
	}
	directory := filepath.Clean(os.Getenv("HYPERCDR_STORAGE_TEST_EVIDENCE_DIR"))
	if !strings.HasPrefix(directory, "/data/hypercdr-runtime/") {
		t.Fatal("evidence must be outside repository")
	}
	class := os.Getenv("HYPERCDR_STORAGE_TEST_CLASS")
	if class == "" {
		t.Fatal("explicit source storage class required")
	}
	config.Timeout = 15 * time.Second
	reader, err := NewKubernetesClusterReaderForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	image := os.Getenv("HYPERCDR_STORAGE_TEST_IMAGE")
	if image == "" {
		t.Fatal("explicit probe-capable test Agent image required")
	}
	var result StorageValidationResult
	if os.Getenv("HYPERCDR_STORAGE_TEST_SOURCE_ONLY") == "1" {
		result = reader.ValidateSourceStorageClass(ctx, "hypercdr-agent", class, time.Now().UTC().Format(time.RFC3339Nano), image)
	} else {
		result = reader.ValidateStorageClass(ctx, "hypercdr-agent", class, time.Now().UTC().Format(time.RFC3339Nano), image)
	}
	if err := os.MkdirAll(directory, 0750); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "result.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Log(string(raw))
	expected := os.Getenv("HYPERCDR_STORAGE_TEST_EXPECTED_STATUS")
	if expected == "" {
		expected = "passed"
	}
	if result.Status != expected || result.CleanupError != "" {
		t.Fatal("storage validation did not pass and clean up")
	}
}
