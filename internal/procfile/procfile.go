package procfile

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// Process is one named command from a Procfile.
type Process struct {
	Name    string
	Command string
	Line    int
	// Port is the value of $PORT for this process; 0 leaves the inherited
	// environment alone.
	Port int
}

// PortStep is the gap between the ports of consecutive Procfile entries.
const PortStep = 100

// AssignPorts gives each process base + PortStep * its Procfile position.
// Call it on the full Procfile before Select, so skipping a process never
// shifts the ports of the others.
func AssignPorts(all []Process, base int) error {
	if base < 1 || base > 65535 {
		return fmt.Errorf("port %d out of range (1-65535)", base)
	}
	if len(all) == 0 {
		return nil
	}
	if last := base + PortStep*(len(all)-1); last > 65535 {
		return fmt.Errorf("port %d for %q is out of range (1-65535); use a lower base port", last, all[len(all)-1].Name)
	}
	for index := range all {
		all[index].Port = base + PortStep*index
	}
	return nil
}

// Parse reads Procfile-compatible "name: command" entries.
func Parse(r io.Reader) ([]Process, error) {
	scanner := bufio.NewScanner(r)
	processes := make([]Process, 0)
	seen := make(map[string]int)

	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}

		name, command, ok := strings.Cut(text, ":")
		name = strings.TrimSpace(name)
		command = strings.TrimSpace(command)
		if !ok || name == "" || command == "" {
			return nil, fmt.Errorf("line %d: expected name: command", line)
		}
		if previous, exists := seen[name]; exists {
			return nil, fmt.Errorf("line %d: duplicate process %q (first defined on line %d)", line, name, previous)
		}

		seen[name] = line
		processes = append(processes, Process{Name: name, Command: command, Line: line})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read Procfile: %w", err)
	}
	if len(processes) == 0 {
		return nil, fmt.Errorf("no processes found")
	}
	return processes, nil
}

// Select returns the processes to run, in Procfile order. An empty include
// list selects every process; exclude then removes names from that set.
// Unknown names are errors so a typo never silently skips a process.
func Select(all []Process, include, exclude []string) ([]Process, error) {
	known := make(map[string]bool, len(all))
	for _, process := range all {
		known[process.Name] = true
	}
	for _, names := range [][]string{include, exclude} {
		for _, name := range names {
			if !known[name] {
				return nil, fmt.Errorf("unknown process %q (Procfile has: %s)", name, processNames(all))
			}
		}
	}

	included := make(map[string]bool, len(include))
	for _, name := range include {
		included[name] = true
	}
	excluded := make(map[string]bool, len(exclude))
	for _, name := range exclude {
		excluded[name] = true
	}

	selected := make([]Process, 0, len(all))
	for _, process := range all {
		if len(include) > 0 && !included[process.Name] {
			continue
		}
		if excluded[process.Name] {
			continue
		}
		selected = append(selected, process)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no processes selected")
	}
	return selected, nil
}

func processNames(processes []Process) string {
	names := make([]string, 0, len(processes))
	for _, process := range processes {
		names = append(names, process.Name)
	}
	return strings.Join(names, ", ")
}
