package podvolume

import (
	"context"
	"testing"
	"time"
)

func TestVolumeInactivitySurvivesMultipleWindowsWhileBytesAdvance(t *testing.T) {
	ctx, cancel := WithInactivityTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	for bytes := int64(0); bytes < 8; bytes++ {
		select {
		case <-ctx.Done():
			t.Fatal("volume timed out while bytes were advancing")
		case <-time.After(60 * time.Millisecond):
			observeVolumeActivity(ctx, "InProgress", "InProgress", bytes, bytes+1)
		}
	}
	// Equal-status updates are the equivalent of informer heartbeats.
	for range 10 {
		observeVolumeActivity(ctx, "InProgress", "InProgress", 8, 8)
		select {
		case <-ctx.Done():
			return
		case <-time.After(60 * time.Millisecond):
		}
	}
	t.Fatal("unchanged counter prevented the inactivity timeout")
}
