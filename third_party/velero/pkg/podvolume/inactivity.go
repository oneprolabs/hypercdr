package podvolume

import (
	"context"
	"time"
)

type volumeActivityKey struct{}

// WithInactivityTimeout cancels after a period without a confirmed volume
// state transition or an increase in transferred bytes.
func WithInactivityTimeout(parent context.Context, inactivity time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if inactivity <= 0 {
		return ctx, cancel
	}
	progress := make(chan struct{}, 1)
	go func() {
		timer := time.NewTimer(inactivity)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-progress:
				timer.Reset(inactivity)
			case <-timer.C:
				select {
				case <-progress:
					timer.Reset(inactivity)
				default:
					cancel()
					return
				}
			}
		}
	}()
	return context.WithValue(ctx, volumeActivityKey{}, progress), cancel
}

// observeVolumeActivity must be called only for the owning operation.
func observeVolumeActivity(ctx context.Context, oldPhase, phase string, oldBytes, bytes int64) {
	if bytes <= oldBytes && (phase == "" || phase == oldPhase) {
		return
	}
	if progress, ok := ctx.Value(volumeActivityKey{}).(chan struct{}); ok {
		select {
		case progress <- struct{}{}:
		default:
		}
	}
}
