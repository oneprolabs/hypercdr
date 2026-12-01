package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

func (r *KubernetesClusterReader) CleanupStorageValidationRun(ctx context.Context, runID string) error {
	if runID == "" {
		return fmt.Errorf("storage validation run identity required")
	}
	namespaces, err := r.clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: "hypercdr.io/storage-validation"})
	if err != nil {
		return err
	}
	for _, namespace := range namespaces.Items {
		if !strings.HasPrefix(namespace.Name, "hcdr-storage-validation-") || namespace.Annotations["hypercdr.io/storage-validation-run"] != runID || namespace.Labels["hypercdr.io/storage-validation"] == "" {
			continue
		}
		err := r.clientset.CoreV1().Namespaces().Delete(ctx, namespace.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &namespace.UID}})
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		if err := wait.PollUntilContextCancel(ctx, time.Second, true, func(check context.Context) (bool, error) {
			_, err := r.clientset.CoreV1().Namespaces().Get(check, namespace.Name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				return true, nil
			}
			return false, err
		}); err != nil {
			return err
		}
	}
	return nil
}
