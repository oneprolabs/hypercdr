package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

type releaseHTTPError struct {
	status    int
	operation string
}

func (e *releaseHTTPError) Error() string { return fmt.Sprintf("%s: HTTP %d", e.operation, e.status) }

func transientReleaseError(err error) bool {
	var response *releaseHTTPError
	if errors.As(err, &response) {
		return response.status == 408 || response.status == 429 || response.status == 500 || response.status == 502 || response.status == 503 || response.status == 504
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// Only read operations are retried. The caller's deadline bounds all attempts,
// authentication exchanges and backoff; cancellation never starts another try.
func retryReleaseRead(ctx context.Context, read func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = read()
		if err == nil || !transientReleaseError(err) || attempt == 2 {
			return err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}
