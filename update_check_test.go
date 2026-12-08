package conductor

import (
	"context"
	"testing"
	"time"

	"github.com/gechr/clive"
	"github.com/gechr/clive/notify"
	"github.com/gechr/clive/updater/brew"
	"github.com/stretchr/testify/require"
)

// outdatedApp returns an App whose update check has cached v2.0.0, published
// long ago, while the running build is v1.0.0.
func outdatedApp(t *testing.T, grace time.Duration) App {
	t.Helper()
	tool := brew.New(clive.Info{Module: "github.com/gechr/demo"})
	opts := []notify.Option{
		notify.WithCacheDir(t.TempDir()),
		notify.WithCurrentVersion("v1.0.0"),
		notify.WithReleaseFunc(func(context.Context) (notify.Release, error) {
			return notify.Release{
				Ref:       "v2.0.0",
				Published: time.Now().Add(-30 * 24 * time.Hour),
			}, nil
		}),
	}
	// The first lookup has no cache, so it refreshes in the background.
	notify.Pending(tool, opts...)
	require.True(t, notify.AwaitRefresh(5*time.Second))
	return App{Name: "demo", Updater: tool, NotifyOptions: opts, UpdateGrace: grace}
}

func TestCheckUpdateRefusesPastGrace(t *testing.T) {
	rt := New(outdatedApp(t, 72*time.Hour))

	flush, err := rt.CheckUpdate("greet")
	require.NotNil(t, flush)
	require.ErrorIs(t, err, notify.ErrOutdated)
	require.EqualError(
		t,
		err,
		"demo 1.0.0 is outdated - run 'demo update' to upgrade to 2.0.0 (or set DEMO_ALLOW_OUTDATED=1 to run anyway)",
	)
}

func TestCheckUpdateKeepsSkipVerbsRunnable(t *testing.T) {
	rt := New(outdatedApp(t, 72*time.Hour))

	for _, command := range []string{"update", "version", "help", "__complete greet"} {
		flush, err := rt.CheckUpdate(command)
		require.NotNil(t, flush)
		require.NoError(t, err, command)
	}
}

func TestCheckUpdateWithoutGraceOnlyHints(t *testing.T) {
	rt := New(outdatedApp(t, 0))

	flush, err := rt.CheckUpdate("greet")
	require.NotNil(t, flush)
	require.NoError(t, err)
}

func TestCheckUpdateNilUpdaterIsNoop(t *testing.T) {
	rt := New(App{Name: "demo", UpdateGrace: time.Hour})

	flush, err := rt.CheckUpdate("greet")
	require.NotNil(t, flush)
	require.NoError(t, err)
	flush()
}
