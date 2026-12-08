package conductor

import (
	"slices"
	"strings"

	"github.com/gechr/clive"
	"github.com/gechr/clive/notify"
	xslices "github.com/gechr/x/slices"
)

// notifySkipVerbs are command verbs that never trigger an update check: the
// update flow itself, version output, help, and shell-completion machinery.
var notifySkipVerbs = []string{"update", "version", "help", "completion", "__complete"}

// Notify starts the passive update check for the resolved command and
// returns a flush function - never nil - that the caller runs after the
// command completes, so the hint trails normal output. The check is skipped
// when App.Updater is nil, when the command's verb is one of the built-in
// skip verbs or App.NotifySkip, or when App.NotifyOnly is set and does not
// contain the verb. clive's <APP>_NO_UPDATE_CHECK kill switch still
// applies underneath.
//
// Notify never refuses to run, so it ignores App.UpdateGrace. Tools that
// dispatch themselves and set UpdateGrace call [Runtime.CheckUpdate] instead.
func (r *Runtime) Notify(command string) func() {
	if !r.notifyEnabled(command) {
		return func() {}
	}
	return notify.Check(r.App.Updater, r.notifyOptions()...)
}

// CheckUpdate is [Runtime.Notify] with App.UpdateGrace enforced: it returns
// a [*notify.OutdatedError] when the build has been outdated for longer than
// the grace period, in which case the caller must not run the command. The
// returned flush function is never nil.
func (r *Runtime) CheckUpdate(command string) (func(), error) {
	if !r.notifyEnabled(command) {
		return func() {}, nil
	}
	return notify.Require(r.App.Updater, r.App.UpdateGrace, r.notifyOptions()...)
}

// notifyEnabled reports whether the update check runs for command.
func (r *Runtime) notifyEnabled(command string) bool {
	return r.App.Updater != nil && !r.notifySkipped(command)
}

// notifyOptions prepends Conductor's own notify options to App.NotifyOptions.
func (r *Runtime) notifyOptions() []notify.Option {
	return append(
		[]notify.Option{notify.WithCurrentVersion(clive.Current())},
		r.App.NotifyOptions...,
	)
}

// notifySkipped reports whether the update check is suppressed for the
// command's leading verb.
func (r *Runtime) notifySkipped(command string) bool {
	verb, _, _ := strings.Cut(strings.TrimSpace(command), " ")
	if len(r.App.NotifyOnly) > 0 {
		return !slices.Contains(r.App.NotifyOnly, verb)
	}
	return xslices.ContainedByAny(verb, notifySkipVerbs, r.App.NotifySkip)
}
