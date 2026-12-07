package procfile

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	input := `# local services

web: unset PORT && bin/rails server
js: yarn build --watch
worker: bundle exec sidekiq -C config/sidekiq.yml
`
	got, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(Parse()) = %d, want 3", len(got))
	}
	if got[0].Name != "web" || got[0].Command != "unset PORT && bin/rails server" {
		t.Fatalf("first process = %#v", got[0])
	}
}

func TestParseRejectsInvalidAndDuplicateEntries(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "missing colon", input: "web bin/rails server", want: "expected name: command"},
		{name: "missing command", input: "web:", want: "expected name: command"},
		{name: "duplicate", input: "web: one\nweb: two", want: "duplicate process"},
		{name: "empty", input: "\n# comment", want: "no processes found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tt.input))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Parse() error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestSelect(t *testing.T) {
	all := []Process{
		{Name: "web", Command: "rails s"},
		{Name: "worker", Command: "sidekiq"},
		{Name: "js", Command: "yarn build --watch"},
		{Name: "release", Command: "rails db:migrate"},
	}

	tests := []struct {
		name    string
		include []string
		exclude []string
		want    []string
		wantErr string
	}{
		{name: "no selection runs everything", want: []string{"web", "worker", "js", "release"}},
		{name: "include keeps Procfile order", include: []string{"js", "web"}, want: []string{"web", "js"}},
		{name: "include ignores repeats", include: []string{"web", "web"}, want: []string{"web"}},
		{name: "exclude removes names", exclude: []string{"release", "worker"}, want: []string{"web", "js"}},
		{name: "exclude applies after include", include: []string{"web", "worker"}, exclude: []string{"worker"}, want: []string{"web"}},
		{name: "unknown include", include: []string{"wrker"}, wantErr: `unknown process "wrker" (Procfile has: web, worker, js, release)`},
		{name: "unknown exclude", exclude: []string{"db"}, wantErr: `unknown process "db"`},
		{name: "nothing left", include: []string{"web"}, exclude: []string{"web"}, wantErr: "no processes selected"},
		{name: "everything excluded", exclude: []string{"web", "worker", "js", "release"}, wantErr: "no processes selected"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Select(all, tt.include, tt.exclude)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Select() error = %v, want error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Select() error = %v", err)
			}
			names := make([]string, 0, len(got))
			for _, process := range got {
				names = append(names, process.Name)
			}
			if strings.Join(names, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("Select() = %v, want %v", names, tt.want)
			}
		})
	}
}

func TestAssignPortsFollowsProcfileOrder(t *testing.T) {
	all := []Process{{Name: "web"}, {Name: "js"}, {Name: "worker"}}
	if err := AssignPorts(all, 5100); err != nil {
		t.Fatalf("AssignPorts: %v", err)
	}
	for index, want := range []int{5100, 5200, 5300} {
		if all[index].Port != want {
			t.Fatalf("%s port = %d, want %d", all[index].Name, all[index].Port, want)
		}
	}

	// Selection keeps each process's port, so skipping one shifts nothing.
	selected, err := Select(all, nil, []string{"js"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if selected[1].Name != "worker" || selected[1].Port != 5300 {
		t.Fatalf("selected[1] = %#v, want worker on 5300", selected[1])
	}
}

func TestAssignPortsRejectsOutOfRange(t *testing.T) {
	tests := []struct {
		name string
		base int
		want string
	}{
		{name: "zero base", base: 0, want: "port 0 out of range"},
		{name: "base too high", base: 70000, want: "port 70000 out of range"},
		{name: "last process overflows", base: 65500, want: `port 65700 for "worker" is out of range`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			all := []Process{{Name: "web"}, {Name: "js"}, {Name: "worker"}}
			err := AssignPorts(all, test.base)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("AssignPorts(%d) error = %v, want %q", test.base, err, test.want)
			}
		})
	}
}
