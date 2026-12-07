package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maful/inline/internal/process"
	"github.com/maful/inline/internal/procfile"
	"github.com/maful/inline/internal/ui"
	"github.com/maful/inline/internal/updater"
)

var (
	version      = "dev"
	distribution = "source"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return // -h already printed the usage
		}
		fatal("%v", err)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "version":
			return runVersion(args[1:], stdout, stderr)
		case "update", "upgrade":
			return runUpdate(ctx, args[1:], stdout, stderr)
		case "--version":
			if len(args) != 1 {
				return fmt.Errorf("--version does not accept arguments")
			}
			printVersion(stdout, false)
			return nil
		}
	}

	opts, err := parseStartArgs(args, stderr)
	if err != nil {
		return err
	}

	procfilePath, root, err := resolvePaths(opts.procfile, opts.procfileSet, opts.root)
	if err != nil {
		return err
	}

	file, err := os.Open(procfilePath)
	if err != nil {
		return fmt.Errorf("open %s: %w", procfilePath, err)
	}
	defer file.Close()

	processes, err := procfile.Parse(file)
	if err != nil {
		return fmt.Errorf("parse %s: %w", procfilePath, err)
	}
	if !opts.noPort {
		base, err := resolvePortBase(opts.port, opts.portSet, os.Getenv("PORT"))
		if err != nil {
			return err
		}
		// Ports follow the full Procfile, so -o and -x never move them.
		if err := procfile.AssignPorts(processes, base); err != nil {
			return err
		}
	}
	processes, err = procfile.Select(processes, opts.include, opts.exclude)
	if err != nil {
		return err
	}
	branch := currentGitBranch(ctx, root)

	supervisor := process.NewSupervisor(processes, root)
	model := ui.New(processes, supervisor, procfilePath, root, branch, displayVersion(currentVersion()))
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())

	if _, err := program.Run(); err != nil {
		supervisor.StopAll()
		return fmt.Errorf("run inline: %w", err)
	}
	supervisor.StopAll()
	return nil
}

type startOptions struct {
	procfile    string
	procfileSet bool
	root        string
	include     []string
	exclude     []string
	port        int
	portSet     bool
	noPort      bool
}

// defaultPortBase is the first process's $PORT when neither -p nor $PORT is
// set. Foreman's 5000 is taken by AirPlay Receiver on macOS.
const defaultPortBase = 5100

// resolvePortBase picks the first process's port: -p, then the $PORT Inline
// was started with (as Foreman does), then defaultPortBase.
func resolvePortBase(flagPort int, flagSet bool, envPort string) (int, error) {
	if flagSet {
		return flagPort, nil
	}
	if envPort = strings.TrimSpace(envPort); envPort == "" {
		return defaultPortBase, nil
	}
	port, err := strconv.Atoi(envPort)
	if err != nil {
		return 0, fmt.Errorf("$PORT %q is not a port number (set a base with -p, or turn ports off with -N)", envPort)
	}
	return port, nil
}

// nameList is a repeatable flag that also accepts comma-separated names, so
// -x a -x b and -x a,b mean the same thing.
type nameList []string

func (l *nameList) String() string { return strings.Join(*l, ",") }

func (l *nameList) Set(value string) error {
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			*l = append(*l, name)
		}
	}
	return nil
}

// startUsage is written by hand so each flag's short and long names share one
// line; the default flag usage would list -o and -only as separate flags.
const startUsage = `Usage:
  inline [flags]
  inline version [--short]
  inline update

Flags:
  -f path              Procfile to load (default "Procfile"; with -d alone, the Procfile in that directory)
  -d dir               app root directory where commands run (default: the Procfile's directory)
  -o, --only names     run only these processes; comma-separate or repeat for more
  -x, --except names   skip these processes; comma-separate or repeat for more
  -p, --port base      $PORT for the first process, +100 for each next one (default: $PORT, else 5100)
  -N, --no-port        don't set $PORT; processes inherit Inline's environment
`

// parseStartArgs reads the flags for starting inline. Process selection uses
// flags rather than positional names, so a process can never collide with a
// subcommand such as version or update.
func parseStartArgs(args []string, stderr io.Writer) (startOptions, error) {
	flags := flag.NewFlagSet("inline", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(flags.Output(), startUsage) }
	procfileFlag := flags.String("f", "Procfile", "path to a Procfile; with -d alone, the Procfile in that directory")
	rootFlag := flags.String("d", "", "app root directory where commands run (default: the Procfile's directory)")
	var include, exclude nameList
	for _, name := range []string{"o", "only"} {
		flags.Var(&include, name, "run only this process; repeat or comma-separate for more")
	}
	for _, name := range []string{"x", "except"} {
		flags.Var(&exclude, name, "skip this process; repeat or comma-separate for more")
	}
	var port int
	var noPort bool
	for _, name := range []string{"p", "port"} {
		flags.IntVar(&port, name, 0, "$PORT for the first process, +100 for each next one")
	}
	for _, name := range []string{"N", "no-port"} {
		flags.BoolVar(&noPort, name, false, "don't set $PORT")
	}
	if err := flags.Parse(args); err != nil {
		return startOptions{}, err
	}
	if flags.NArg() != 0 {
		return startOptions{}, fmt.Errorf("unexpected argument %q (select processes with -o/--only or -x/--except)", flags.Arg(0))
	}

	opts := startOptions{
		procfile: *procfileFlag,
		root:     *rootFlag,
		include:  include,
		exclude:  exclude,
		port:     port,
		noPort:   noPort,
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "f":
			opts.procfileSet = true
		case "p", "port":
			opts.portSet = true
		}
	})
	if opts.portSet && opts.noPort {
		return startOptions{}, fmt.Errorf("-p/--port and -N/--no-port cannot be used together")
	}
	return opts, nil
}

// resolvePaths decides which Procfile to load and which directory its commands
// run in, following Foreman: -d alone loads ROOT/Procfile, and without -d the
// root is the directory containing the Procfile. An explicit -f is resolved
// against the launch directory, not the root. The returned Procfile path keeps
// the user's spelling for display; the root is absolute.
func resolvePaths(procfileFlag string, procfileSet bool, rootFlag string) (procfilePath, root string, err error) {
	procfilePath = procfileFlag
	if rootFlag != "" && !procfileSet {
		procfilePath = filepath.Join(rootFlag, "Procfile")
	}

	requested := rootFlag
	if requested == "" {
		requested = filepath.Dir(procfilePath)
	}
	root, err = filepath.Abs(requested)
	if err != nil {
		return "", "", fmt.Errorf("resolve root %s: %w", requested, err)
	}
	if rootFlag == "" {
		// The root is the Procfile's own directory; opening the Procfile
		// reports a missing path more clearly than a root check would.
		return procfilePath, root, nil
	}
	info, err := os.Stat(root)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return "", "", fmt.Errorf("root %s: %w", root, err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("root %s: not a directory", root)
	}
	return procfilePath, root, nil
}

func currentGitBranch(ctx context.Context, workingDirectory string) string {
	output, err := exec.CommandContext(
		ctx,
		"git", "-C", workingDirectory, "symbolic-ref", "--quiet", "--short", "HEAD",
	).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func runVersion(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("inline version", flag.ContinueOnError)
	flags.SetOutput(stderr)
	short := flags.Bool("short", false, "print only the version number")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("version: unexpected argument %q", flags.Arg(0))
	}
	printVersion(stdout, *short)
	return nil
}

func runUpdate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("inline update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("update: unexpected argument %q", flags.Arg(0))
	}

	switch distribution {
	case "standalone":
		return updater.Update(ctx, updater.Options{
			CurrentVersion: currentVersion(),
			Stdout:         stdout,
		})
	case "homebrew":
		fmt.Fprintln(stdout, "Inline is managed by Homebrew. Run: brew upgrade inline")
		return nil
	case "source":
		fmt.Fprintln(stdout, "Inline was installed from source. Run: go install github.com/maful/inline@latest")
		return nil
	default:
		return fmt.Errorf("updates are not supported for distribution %q", distribution)
	}
}

func printVersion(output io.Writer, short bool) {
	value := currentVersion()
	if short {
		fmt.Fprintln(output, strings.TrimPrefix(value, "v"))
		return
	}
	fmt.Fprintf(output, "inline %s (%s)\n", displayVersion(value), distribution)
}

func displayVersion(value string) string {
	if value != "dev" && !strings.HasPrefix(value, "v") {
		value = "v" + value
	}
	return value
}

func currentVersion() string {
	if version != "dev" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "inline: "+format+"\n", args...)
	os.Exit(1)
}
