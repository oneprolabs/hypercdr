package saas

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBillingActionWaitsForReconciliation(t *testing.T) {
	service, _ := newTestService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unlock, err := service.billingLock(ctx, "lock-wait-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	result := make(chan error, 1)
	go func() {
		release, failure := service.waitBillingLock(ctx, "lock-wait-test")
		if release != nil {
			release()
		}
		result <- failure
	}()
	select {
	case failure := <-result:
		t.Fatalf("must wait while reconciliation holds the lock: %v", failure)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	unlock = nil
	if failure := <-result; failure != nil {
		t.Fatalf("must proceed after reconciliation finishes: %v", failure)
	}
	release, err := service.billingLock(ctx, "lock-wait-test")
	if err != nil {
		t.Fatalf("action leaked its lock: %v", err)
	}
	defer release()
	short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	if _, err := service.waitBillingLock(short, "lock-wait-test"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("must honor request cancellation: %v", err)
	}
}
