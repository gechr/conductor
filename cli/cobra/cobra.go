// Package cobra adapts Conductor to cobra-based CLIs: one call wires themed
// help, shell completions, standard flags, version output and update
// notifications onto an existing root command, mirroring the conventions of
// clib's cli/cobra package.
package cobra

import (
	"context"
	"strings"

	clibcobra "github.com/gechr/clib/cli/cobra"
	"github.com/gechr/clib/complete"
	"github.com/gechr/clib/help"
	"github.com/gechr/clog"
	"github.com/gechr/conductor"
	"github.com/gechr/conductor/internal/update"
	cobralib "github.com/spf13/cobra"
)

// Program is the assembled cobra CLI. All fields are exported and may be
// customised between [New] and [Program.Run].
type Program struct {
	Runtime    *conductor.Runtime
	Root       *cobralib.Command
	Completion *clibcobra.Completion
	Flags      *Flags

	cfg   config
	flush func()
	// hooked records the commands whose persistent pre-run hook already runs
	// the prelude.
	hooked map[*cobralib.Command]bool
}

type config struct {
	exitCode        func(error) int
	generator       []func(*complete.Generator)
	helpOptions     []help.Option
	noStandardFlags bool
	sections        []clibcobra.SectionsOption
	selfUpdate      bool
}

// Option configures [New].
type Option func(*Program)

// WithSections configures the help section builder.
func WithSections(opts ...clibcobra.SectionsOption) Option {
	return func(p *Program) { p.cfg.sections = append(p.cfg.sections, opts...) }
}

// WithAlwaysShowExamples shows the Examples section on short help (-h) as well
// as long help (--help). By default examples are hidden on -h.
func WithAlwaysShowExamples() Option {
	return func(p *Program) { p.cfg.helpOptions = append(p.cfg.helpOptions, help.WithAlwaysShowExamples()) }
}

// WithAlwaysShowDescription shows the description blurb on short help (-h) as
// well as long help (--help). By default the description is hidden on -h.
func WithAlwaysShowDescription() Option {
	return func(p *Program) { p.cfg.helpOptions = append(p.cfg.helpOptions, help.WithAlwaysShowDescription()) }
}

// WithGenerator customises the completion generator before completion
// actions run, e.g. to add dynamic argument specs.
func WithGenerator(fn func(*complete.Generator)) Option {
	return func(p *Program) { p.cfg.generator = append(p.cfg.generator, fn) }
}

// WithExitCode maps command errors to exit codes; see [conductor.ExitCode].
func WithExitCode(fn func(error) int) Option {
	return func(p *Program) { p.cfg.exitCode = fn }
}

// WithVersionCommand adds the standard `version` subcommand.
func WithVersionCommand() Option {
	return func(p *Program) { p.Root.AddCommand(VersionCommand(p.Runtime)) }
}

// WithUpdateCommand adds the standard Homebrew `update` subcommand.
func WithUpdateCommand() Option {
	return func(p *Program) { p.Root.AddCommand(UpdateCommand(p.Runtime)) }
}

// WithoutStandardFlags skips registering --verbose/--quiet/--color, for
// tools whose own flags or output policy already cover those semantics (a
// subcommand's local shorthand may also conflict with the persistent ones).
func WithoutStandardFlags() Option {
	return func(p *Program) { p.cfg.noStandardFlags = true }
}

// WithSelfUpdate adds the hidden +update argument for CLIs without
// subcommands, which have no room for an update command. [Program.Run]
// intercepts it before cobra executes and performs the self-update via
// App.Updater; it is mutually exclusive with every other argument. Shell
// completion offers it as the first argument.
func WithSelfUpdate() Option {
	return func(p *Program) { p.cfg.selfUpdate = true }
}

// New wires Conductor onto root: identity defaults from the App, themed help,
// persistent standard flags, a -V/--version flag, completion flags, and a
// chained persistent pre-run hook that applies the standard flags and runs the
// update check once the command is resolved. Cobra runs only the nearest
// persistent hook by default, so the prelude is also chained onto every
// subcommand that declares its own: those in the tree now, and any added later
// once [Program.Run] executes. A subcommand with its own hook added after New
// is only covered when executing through Run. Add subcommands to root
// before or after New; the completion generator is built at Run time.
func New(app *conductor.Runtime, root *cobralib.Command, opts ...Option) *Program {
	if root.Use == "" {
		root.Use = app.App.Name
	}
	if root.Short == "" {
		root.Short = app.App.Description
	}
	root.SilenceUsage = true
	root.SilenceErrors = true
	root.Version = app.Version()
	root.SetVersionTemplate("{{.Version}}\n")
	// Pre-register the version flag so cobra's lazy init keeps our -V
	// shorthand and help text.
	root.Flags().BoolP("version", "V", false, "Print version information")

	p := &Program{
		Runtime:    app,
		Root:       root,
		Completion: clibcobra.NewCompletion(root),
		Flags:      &Flags{},
		hooked:     map[*cobralib.Command]bool{},
	}

	for _, opt := range opts {
		opt(p)
	}
	if !p.cfg.noStandardFlags {
		p.Flags.Register(root.PersistentFlags())
	}
	// Set the help func after options are applied so section and help-behavior
	// knobs (e.g. WithAlwaysShowDescription) are reflected.
	root.SetHelpFunc(clibcobra.HelpFunc(
		app.Renderer,
		clibcobra.SectionsWithOptions(p.cfg.sections...),
		append([]help.Option{
			help.WithHelpFlags(app.App.HelpShortDesc(), app.App.HelpLongDesc()),
		}, p.cfg.helpOptions...)...,
	))

	p.hook(root)
	p.hookSubcommands(root)

	return p
}

// prelude applies the standard flags and runs the update check.
func (p *Program) prelude(cmd *cobralib.Command) error {
	if err := p.Runtime.ApplyFlags(p.Flags.ConductorFlags()); err != nil {
		return err
	}
	flush, err := p.Runtime.CheckUpdate(commandVerb(p.Root, cmd))
	if err != nil {
		return err
	}
	p.flush = flush
	return nil
}

// hook chains the prelude in front of c's own persistent pre-run hook, in
// either form, and gives c one when it has none. Exactly one wrapper runs the
// prelude per execution, chosen by structure rather than state, so repeated
// executions each check: by default cobra runs only the nearest persistent
// hook, so that wrapper owns it, while with [cobralib.EnableTraverseRunHooks]
// every hook runs root-first and the root's wrapper owns it.
func (p *Program) hook(c *cobralib.Command) {
	if p.hooked[c] {
		return
	}
	p.hooked[c] = true
	prevE, prev := c.PersistentPreRunE, c.PersistentPreRun
	c.PersistentPreRun = nil
	c.PersistentPreRunE = func(cmd *cobralib.Command, args []string) error {
		if c == p.Root || !cobralib.EnableTraverseRunHooks {
			if err := p.prelude(cmd); err != nil {
				return err
			}
		}
		switch {
		case prevE != nil:
			return prevE(cmd, args)
		case prev != nil:
			prev(cmd, args)
		}
		return nil
	}
}

// hookSubcommands chains the prelude onto every subcommand that declares its
// own persistent hook, since that hook would otherwise shadow the root's.
func (p *Program) hookSubcommands(c *cobralib.Command) {
	for _, sub := range c.Commands() {
		if sub.PersistentPreRunE != nil || sub.PersistentPreRun != nil {
			p.hook(sub)
		}
		p.hookSubcommands(sub)
	}
}

// Run is the one-call happy path: completion preflight, execute, deferred
// update-hint flush, and exit code mapping. The caller passes the result to
// os.Exit.
func (p *Program) Run(ctx context.Context, args []string) int {
	if handled, code := p.completion(); handled {
		return code
	}

	// Self-update runs before cobra executes, like completion; the argument is
	// mutually exclusive with every other argument.
	if p.cfg.selfUpdate {
		if requested, err := update.Requested(args); requested {
			if err == nil {
				err = update.Run(ctx, p.Runtime, update.Options{})
			}
			return conductor.ExitCode(err, p.cfg.exitCode)
		}
	}

	p.flush = nil
	p.hookSubcommands(p.Root)
	p.Root.SetArgs(args)
	err := p.Root.ExecuteContext(ctx)
	if p.flush != nil {
		p.flush()
	}
	return conductor.ExitCode(err, p.cfg.exitCode)
}

// Generator builds the completion generator from the assembled command tree.
func (p *Program) Generator() *complete.Generator {
	gen := complete.NewGenerator(p.Runtime.App.Name).FromFlags(clibcobra.FlagMeta(p.Root))
	gen.Specs = append(gen.Specs,
		complete.Spec{ShortFlag: "h", Terse: p.Runtime.App.HelpShortDesc()},
		complete.Spec{LongFlag: "help", Terse: p.Runtime.App.HelpLongDesc()},
	)
	if p.cfg.selfUpdate {
		gen.SoleArgs = append(gen.SoleArgs, update.SoleArg)
	}
	gen.Subs = clibcobra.Subcommands(p.Root)
	for _, fn := range p.cfg.generator {
		fn(gen)
	}
	return gen
}

// completion executes a pre-parse completion action when one was requested.
func (p *Program) completion() (bool, int) {
	cf, args, ok := clibcobra.Preflight()
	if !ok {
		return false, 0
	}
	if _, err := cf.Handle(p.Generator(), nil, complete.WithArgs(args)); err != nil {
		clog.Error().Err(err).Msg("Completion failed")
		return true, 1
	}
	return true, 0
}

// commandVerb returns the first subcommand segment of cmd's path, the verb
// Conductor's notify skip logic keys on.
func commandVerb(root, cmd *cobralib.Command) string {
	path := strings.TrimPrefix(cmd.CommandPath(), root.Name())
	return strings.TrimSpace(path)
}
