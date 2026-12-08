package cobra_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/gechr/clive"
	"github.com/gechr/clive/notify"
	"github.com/gechr/clive/updater/brew"
	"github.com/gechr/clog"
	"github.com/gechr/conductor"
	ccobra "github.com/gechr/conductor/cli/cobra"
	cobralib "github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// newCheckedProgram builds a program whose update check has cached v2.0.0,
// published long ago, while the running build is v1.0.0 - or is current when
// outdated is false.
func newCheckedProgram(t *testing.T, root *cobralib.Command, outdated bool) *ccobra.Program {
	t.Helper()
	prog, _ := newCountingProgram(t, root, outdated)
	return prog
}

// newCountingProgram is newCheckedProgram that also reports how many update
// verdicts have been evaluated since it was built.
func newCountingProgram(
	t *testing.T,
	root *cobralib.Command,
	outdated bool,
) (*ccobra.Program, *int) {
	t.Helper()
	checks := new(int)
	current := "v2.0.0"
	if outdated {
		current = "v1.0.0"
	}
	tool := brew.New(clive.Info{Module: "github.com/gechr/demo"})
	opts := []notify.Option{
		notify.WithCacheDir(t.TempDir()),
		notify.WithCurrentVersion(current),
		notify.WithReleaseFunc(func(context.Context) (notify.Release, error) {
			return notify.Release{
				Ref:       "v2.0.0",
				Published: time.Now().Add(-30 * 24 * time.Hour),
			}, nil
		}),
		notify.WithComparator(func(current, latest string) bool {
			*checks++
			return current != latest
		}),
	}
	notify.Pending(tool, opts...)
	require.True(t, notify.AwaitRefresh(5*time.Second))
	*checks = 0

	app := conductor.New(conductor.App{
		Name:          "demo",
		Updater:       tool,
		NotifyOptions: opts,
		UpdateGrace:   72 * time.Hour,
	})
	root.SetOut(new(bytes.Buffer))
	root.SetErr(new(bytes.Buffer))
	return ccobra.New(app, root), checks
}

// nestedTree returns root -> group -> greet, where group declares its own
// persistent hook, recording which hooks and actions ran.
func nestedTree(ran map[string]bool) *cobralib.Command {
	root := &cobralib.Command{
		PersistentPreRun: func(*cobralib.Command, []string) { ran["root"] = true },
	}
	group := &cobralib.Command{
		Use: "group",
		PersistentPreRunE: func(*cobralib.Command, []string) error {
			ran["group"] = true
			return nil
		},
	}
	group.AddCommand(&cobralib.Command{
		Use:  "greet",
		RunE: func(*cobralib.Command, []string) error { ran["greet"] = true; return nil },
	})
	root.AddCommand(group, &cobralib.Command{
		Use:  "hello",
		RunE: func(*cobralib.Command, []string) error { ran["hello"] = true; return nil },
	})
	return root
}

func TestRunRefusesOutdatedBuildBehindNestedHook(t *testing.T) {
	clog.SetLevel(clog.LevelFatal)
	t.Cleanup(func() { clog.SetLevel(clog.LevelInfo) })

	ran := map[string]bool{}
	prog := newCheckedProgram(t, nestedTree(ran), true)

	require.Equal(t, 1, prog.Run(context.Background(), []string{"group", "greet"}))
	require.Empty(t, ran, "neither the nested hook nor the action may run")
}

func TestRunRefusesOutdatedBuildAtRoot(t *testing.T) {
	clog.SetLevel(clog.LevelFatal)
	t.Cleanup(func() { clog.SetLevel(clog.LevelInfo) })

	ran := map[string]bool{}
	prog := newCheckedProgram(t, nestedTree(ran), true)

	require.Equal(t, 1, prog.Run(context.Background(), []string{"hello"}))
	require.Empty(t, ran)
}

func TestRunKeepsUserHooksWhenCurrent(t *testing.T) {
	ran := map[string]bool{}
	prog := newCheckedProgram(t, nestedTree(ran), false)

	require.Equal(t, 0, prog.Run(context.Background(), []string{"group", "greet"}))
	require.Equal(
		t,
		map[string]bool{"group": true, "greet": true},
		ran,
		"cobra runs only the nearest persistent hook",
	)

	clear(ran)
	require.Equal(t, 0, prog.Run(context.Background(), []string{"hello"}))
	require.Equal(
		t,
		map[string]bool{"root": true, "hello": true},
		ran,
		"a non-E root hook is preserved",
	)
}

func TestDirectExecutionsEachCheck(t *testing.T) {
	ran := map[string]bool{}
	prog := newCheckedProgram(t, nestedTree(ran), true)

	for range 2 {
		prog.Root.SetArgs([]string{"group", "greet"})
		require.ErrorIs(t, prog.Root.ExecuteContext(context.Background()), notify.ErrOutdated)
	}
	prog.Root.SetArgs([]string{"hello"})
	require.ErrorIs(t, prog.Root.ExecuteContext(context.Background()), notify.ErrOutdated)
	require.Empty(t, ran)
}

//nolint:paralleltest // cobra.EnableTraverseRunHooks is global
func TestTraverseRunHooksChecksOnce(t *testing.T) {
	cobralib.EnableTraverseRunHooks = true
	t.Cleanup(func() { cobralib.EnableTraverseRunHooks = false })

	ran := map[string]bool{}
	prog, checks := newCountingProgram(t, nestedTree(ran), false)
	for range 2 {
		clear(ran)
		*checks = 0
		prog.Root.SetArgs([]string{"group", "greet"})
		require.NoError(t, prog.Root.ExecuteContext(context.Background()))
		require.Equal(t, map[string]bool{"root": true, "group": true, "greet": true}, ran)
		require.Equal(t, 1, *checks, "every hook runs but only the root's checks")
	}

	clear(ran)
	outdated := newCheckedProgram(t, nestedTree(ran), true)
	outdated.Root.SetArgs([]string{"group", "greet"})
	require.ErrorIs(t, outdated.Root.ExecuteContext(context.Background()), notify.ErrOutdated)
	require.Empty(t, ran)
}
