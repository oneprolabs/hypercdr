package provider

import (
	"context"
	"testing"

	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/cachemetrics"
	"github.com/sirupsen/logrus"
	"github.com/velero-io/velero/pkg/uploader"
	"github.com/velero-io/velero/pkg/uploader/kopia"
)

type cacheContextUpdater struct{}

func (cacheContextUpdater) UpdateProgress(*uploader.Progress) {}

func TestRestorePreservesTaskCacheObserverWithoutChangingCancelChannel(t *testing.T) {
	original := kopiaRestoreFunc
	t.Cleanup(func() { kopiaRestoreFunc = original })
	observer := cachemetrics.New(true, true)
	ctx, cancel := context.WithCancel(cachemetrics.WithObserver(context.Background(), observer))
	defer cancel()
	called := false
	kopiaRestoreFunc = func(ctx context.Context, _ repo.RepositoryWriter, _ *kopia.Progress, _, _ string, _ bool, _ uploader.PersistentVolumeMode, _ map[string]string, _ logrus.FieldLogger, cancelled chan struct{}) (int64, int32, bool, error) {
		called = true
		if cachemetrics.FromContext(ctx) != observer {
			t.Fatal("per-task cache context was lost")
		}
		if ctx.Done() != nil || cancelled == nil {
			t.Fatal("restore cancellation behavior changed")
		}
		return 0, 0, false, nil
	}
	provider := &kopiaProvider{log: logrus.New()}
	if _, _, _, err := provider.RunRestore(ctx, "snapshot", "/unused", false, CBTParam{}, uploader.PersistentVolumeFilesystem, nil, cacheContextUpdater{}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("restore was not called")
	}
}
