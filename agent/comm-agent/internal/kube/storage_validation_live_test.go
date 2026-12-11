package kube

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	if parameters := os.Getenv("HYPERCDR_STORAGE_TEST_TEMPORARY_PARAMETERS"); parameters != "" {
		var values map[string]string
		if err := json.Unmarshal([]byte(parameters), &values); err != nil || values == nil {
			t.Fatalf("invalid temporary parameters: %v", err)
		}
		classes := reader.clientset.StorageV1().StorageClasses()
		before, err := classes.List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		result = reader.ValidateSnapshotStorage(ctx, "hypercdr-agent", class, time.Now().UTC().Format(time.RFC3339Nano), image, SnapshotStorageSelection{
			Namespace: os.Getenv("HYPERCDR_STORAGE_TEST_SOURCE_NAMESPACE"), PVC: os.Getenv("HYPERCDR_STORAGE_TEST_SOURCE_PVC"),
			SnapshotClass: os.Getenv("HYPERCDR_STORAGE_TEST_SNAPSHOT_CLASS"), TemporaryParameters: &values,
		}, nil)
		name := result.TemporaryStorageClass
		if result.TemporaryFingerprint != "" && strings.HasPrefix(name, "hcdr-snapshot-temp-") {
			reused := false
			for _, previous := range before.Items {
				reused = reused || previous.Name == name
			}
			if !reused {
				t.Cleanup(func() {
					cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					item, err := classes.Get(cleanup, name, metav1.GetOptions{})
					if err == nil && temporaryStorageFingerprint(item) == result.TemporaryFingerprint {
						err = classes.Delete(cleanup, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &item.UID}})
					}
					if err != nil {
						t.Errorf("cleanup dedicated test StorageClass: %v", err)
					}
				})
			}
		}
		if result.Status == "passed" && (name == class || result.TemporaryFingerprint == "") {
			t.Fatal("dedicated class was not used")
		}
	} else if os.Getenv("HYPERCDR_STORAGE_TEST_SOURCE_ONLY") == "1" {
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
