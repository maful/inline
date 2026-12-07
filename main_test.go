package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentGitBranch(t *testing.T) {
	repository := t.TempDir()
	command := exec.Command("git", "init", "--initial-branch", "feature/header", repository)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("initialize test repository: %v: %s", err, output)
	}

	if got, want := currentGitBranch(context.Background(), repository), "feature/header"; got != want {
		t.Fatalf("currentGitBranch() = %q, want %q", got, want)
	}
	if got := currentGitBranch(context.Background(), t.TempDir()); got != "" {
		t.Fatalf("currentGitBranch() outside repository = %q, want empty", got)
	}
}

func TestVersionCommand(t *testing.T) {
	originalVersion := version
	originalDistribution := distribution
	t.Cleanup(func() {
		version = originalVersion
		distribution = originalDistribution
	})
	version = "1.2.3"
	distribution = "standalone"

	var output bytes.Buffer
	if err := run(context.Background(), []string{"version"}, &output, &output); err != nil {
		t.Fatalf("run version: %v", err)
	}
	if got, want := output.String(), "inline v1.2.3 (standalone)\n"; got != want {
		t.Fatalf("version output = %q, want %q", got, want)
	}

	output.Reset()
	if err := run(context.Background(), []string{"version", "--short"}, &output, &output); err != nil {
		t.Fatalf("run short version: %v", err)
	}
	if got, want := output.String(), "1.2.3\n"; got != want {
		t.Fatalf("short version output = %q, want %q", got, want)
	}
}

func TestUpdateUsesInstallationChannel(t *testing.T) {
	originalDistribution := distribution
	t.Cleanup(func() { distribution = originalDistribution })

	tests := []struct {
		name         string
		distribution string
		want         string
	}{
		{name: "homebrew", distribution: "homebrew", want: "brew upgrade inline"},
		{name: "source", distribution: "source", want: "go install github.com/maful/inline@latest"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			distribution = test.distribution
			var output bytes.Buffer
			if err := runUpdate(context.Background(), nil, &output, &output); err != nil {
				t.Fatalf("run update: %v", err)
			}
			if !strings.Contains(output.String(), test.want) {
				t.Fatalf("update output = %q, want it to contain %q", output.String(), test.want)
			}
		})
	}
}

func TestResolvePaths(t *testing.T) {
	launch := t.TempDir()
	for _, dir := range []string{"config", "app"} {
		if err := os.Mkdir(filepath.Join(launch, dir), 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(launch, "notadir"), nil, 0o644); err != nil {
		t.Fatalf("create file: %v", err)
	}
	t.Chdir(launch)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}

	tests := []struct {
		name         string
		procfile     string
		procfileSet  bool
		root         string
		wantProcfile string
		wantRoot     string
	}{
		{name: "defaults", procfile: "Procfile", wantProcfile: "Procfile", wantRoot: cwd},
		{name: "procfile elsewhere sets root", procfile: "config/Procfile.dev", procfileSet: true, wantProcfile: "config/Procfile.dev", wantRoot: filepath.Join(cwd, "config")},
		{name: "root alone loads its Procfile", procfile: "Procfile", root: "app", wantProcfile: filepath.Join("app", "Procfile"), wantRoot: filepath.Join(cwd, "app")},
		{name: "explicit procfile and root are independent", procfile: "config/Procfile.dev", procfileSet: true, root: "app", wantProcfile: "config/Procfile.dev", wantRoot: filepath.Join(cwd, "app")},
		{name: "explicit default procfile with root", procfile: "Procfile", procfileSet: true, root: "app", wantProcfile: "Procfile", wantRoot: filepath.Join(cwd, "app")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotProcfile, gotRoot, err := resolvePaths(test.procfile, test.procfileSet, test.root)
			if err != nil {
				t.Fatalf("resolvePaths: %v", err)
			}
			if gotProcfile != test.wantProcfile || gotRoot != test.wantRoot {
				t.Fatalf("resolvePaths() = (%q, %q), want (%q, %q)", gotProcfile, gotRoot, test.wantProcfile, test.wantRoot)
			}
		})
	}

	for _, root := range []string{"missing", "notadir"} {
		t.Run("rejects "+root, func(t *testing.T) {
			if _, _, err := resolvePaths("Procfile", false, root); err == nil {
				t.Fatalf("resolvePaths with root %q succeeded, want error", root)
			}
		})
	}
}

func TestRunRejectsMissingRoot(t *testing.T) {
	var output bytes.Buffer
	err := run(context.Background(), []string{"-d", filepath.Join(t.TempDir(), "missing")}, &output, &output)
	if err == nil || !strings.Contains(err.Error(), "root ") {
		t.Fatalf("run with missing root error = %v, want root error", err)
	}
}

func TestRunReportsMissingProcfileDirectoryAsOpenError(t *testing.T) {
	var output bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing", "Procfile")
	err := run(context.Background(), []string{"-f", missing}, &output, &output)
	if err == nil || !strings.HasPrefix(err.Error(), "open ") {
		t.Fatalf("run with missing Procfile directory error = %v, want open error", err)
	}
}

func TestParseStartArgs(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		wantInclude  []string
		wantExclude  []string
		wantProcfile string
		wantSet      bool
	}{
		{name: "no arguments", args: nil, wantProcfile: "Procfile"},
		{name: "short only", args: []string{"-o", "web,worker"}, wantInclude: []string{"web", "worker"}, wantProcfile: "Procfile"},
		{name: "long only repeated", args: []string{"--only", "web", "--only=js"}, wantInclude: []string{"web", "js"}, wantProcfile: "Procfile"},
		{name: "short and long only combine", args: []string{"-o", "web", "--only", "js"}, wantInclude: []string{"web", "js"}, wantProcfile: "Procfile"},
		{name: "repeated except", args: []string{"-x", "release", "--except", "worker"}, wantExclude: []string{"release", "worker"}, wantProcfile: "Procfile"},
		{name: "comma except trims spaces", args: []string{"-x", "release, worker"}, wantExclude: []string{"release", "worker"}, wantProcfile: "Procfile"},
		{name: "only, except and procfile", args: []string{"-o", "web,worker", "-f", "Procfile.dev", "-x", "worker"}, wantInclude: []string{"web", "worker"}, wantExclude: []string{"worker"}, wantProcfile: "Procfile.dev", wantSet: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			opts, err := parseStartArgs(test.args, &output)
			if err != nil {
				t.Fatalf("parseStartArgs: %v", err)
			}
			if got, want := strings.Join(opts.include, ","), strings.Join(test.wantInclude, ","); got != want {
				t.Fatalf("include = %q, want %q", got, want)
			}
			if got, want := strings.Join(opts.exclude, ","), strings.Join(test.wantExclude, ","); got != want {
				t.Fatalf("exclude = %q, want %q", got, want)
			}
			if opts.procfile != test.wantProcfile || opts.procfileSet != test.wantSet {
				t.Fatalf("procfile = (%q, %v), want (%q, %v)", opts.procfile, opts.procfileSet, test.wantProcfile, test.wantSet)
			}
		})
	}
}

func TestRunRejectsUnknownProcess(t *testing.T) {
	procfilePath := filepath.Join(t.TempDir(), "Procfile")
	if err := os.WriteFile(procfilePath, []byte("web: true\nworker: true\n"), 0o644); err != nil {
		t.Fatalf("write Procfile: %v", err)
	}
	var output bytes.Buffer
	err := run(context.Background(), []string{"-f", procfilePath, "-o", "wrker"}, &output, &output)
	if err == nil || !strings.Contains(err.Error(), `unknown process "wrker" (Procfile has: web, worker)`) {
		t.Fatalf("run with unknown process error = %v, want unknown process error", err)
	}
}

func TestParseStartArgsRejectsPositionalNames(t *testing.T) {
	var output bytes.Buffer
	_, err := parseStartArgs([]string{"web"}, &output)
	if err == nil || !strings.Contains(err.Error(), `unexpected argument "web"`) || !strings.Contains(err.Error(), "-o/--only") {
		t.Fatalf("parseStartArgs with positional name error = %v, want hint about -o/--only", err)
	}
}

func TestStartUsageListsEveryFlag(t *testing.T) {
	var output bytes.Buffer
	_, err := parseStartArgs([]string{"-h"}, &output)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseStartArgs(-h) error = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"-f path", "-d dir", "-o, --only names", "-x, --except names", "-p, --port base", "-N, --no-port"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("usage = %q, want it to contain %q", output.String(), want)
		}
	}
}

func TestParseStartArgsPort(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantPort    int
		wantPortSet bool
		wantNoPort  bool
	}{
		{name: "default", args: nil},
		{name: "short port", args: []string{"-p", "3000"}, wantPort: 3000, wantPortSet: true},
		{name: "long port", args: []string{"--port=3000"}, wantPort: 3000, wantPortSet: true},
		{name: "short no-port", args: []string{"-N"}, wantNoPort: true},
		{name: "long no-port", args: []string{"--no-port"}, wantNoPort: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			opts, err := parseStartArgs(test.args, &output)
			if err != nil {
				t.Fatalf("parseStartArgs: %v", err)
			}
			if opts.port != test.wantPort || opts.portSet != test.wantPortSet || opts.noPort != test.wantNoPort {
				t.Fatalf("port options = (%d, %v, %v), want (%d, %v, %v)", opts.port, opts.portSet, opts.noPort, test.wantPort, test.wantPortSet, test.wantNoPort)
			}
		})
	}
}

func TestParseStartArgsRejectsPortWithNoPort(t *testing.T) {
	var output bytes.Buffer
	_, err := parseStartArgs([]string{"-p", "3000", "-N"}, &output)
	if err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("parseStartArgs(-p -N) error = %v, want conflict error", err)
	}
}

func TestResolvePortBase(t *testing.T) {
	tests := []struct {
		name     string
		flagPort int
		flagSet  bool
		env      string
		want     int
	}{
		{name: "default", want: defaultPortBase},
		{name: "env sets base", env: "8000", want: 8000},
		{name: "flag beats env", flagPort: 3000, flagSet: true, env: "8000", want: 3000},
		{name: "blank env uses default", env: " ", want: defaultPortBase},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolvePortBase(test.flagPort, test.flagSet, test.env)
			if err != nil || got != test.want {
				t.Fatalf("resolvePortBase() = (%d, %v), want %d", got, err, test.want)
			}
		})
	}

	if _, err := resolvePortBase(0, false, "web"); err == nil || !strings.Contains(err.Error(), `$PORT "web" is not a port number`) {
		t.Fatalf("resolvePortBase with bad $PORT error = %v, want parse error", err)
	}
}

func TestRunRejectsPortOutOfRange(t *testing.T) {
	procfilePath := filepath.Join(t.TempDir(), "Procfile")
	if err := os.WriteFile(procfilePath, []byte("web: true\nworker: true\n"), 0o644); err != nil {
		t.Fatalf("write Procfile: %v", err)
	}
	var output bytes.Buffer
	err := run(context.Background(), []string{"-f", procfilePath, "-p", "65500"}, &output, &output)
	if err == nil || !strings.Contains(err.Error(), `port 65600 for "worker" is out of range`) {
		t.Fatalf("run with overflowing port error = %v, want out of range error", err)
	}
}
