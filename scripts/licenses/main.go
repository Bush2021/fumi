// Command licenses writes resources/licenses.txt, the licenses of what
// Fumi ships: Go and the Go modules built into Fumi and fumi.com. Run it
// from the module's root after changing a dependency.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The systems Fumi is built for, and its programs there: fumi.com is
// Windows's alone.
var targets = []struct {
	goos, goarch string
	pkgs         []string
}{
	{"windows", "amd64", []string{".", "./cmd/fumicom"}},
	{"windows", "arm64", []string{".", "./cmd/fumicom"}},
	{"darwin", "arm64", []string{"."}},
}

// licenseFile matches the files that hold a license or its notices.
var licenseFile = regexp.MustCompile(`(?i)^(un)?(licen[cs]e|copying|notice|patents)([-._].*)?$`)

type part struct{ name, dir string }

func main() {
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		log.Fatal(err)
	}
	parts := append([]part{{name: "Go", dir: strings.TrimSpace(string(goroot))}}, goModules()...)

	var b bytes.Buffer
	b.WriteString("Fumi is built with the software below, under these licenses.\n")
	for _, p := range parts {
		texts := licenses(p.dir)
		if len(texts) == 0 {
			log.Fatalf("%s has no license file in %s", p.name, p.dir)
		}
		fmt.Fprintf(&b, "\n\n==== %s ====\n", p.name)
		for _, t := range texts {
			b.WriteString("\n")
			b.WriteString(strings.TrimSpace(strings.ReplaceAll(t, "\r\n", "\n")))
			b.WriteString("\n")
		}
	}
	if err := os.WriteFile(filepath.Join("resources", "licenses.txt"), b.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}

// goModules are the modules of the packages Fumi and fumi.com build from,
// on any of their systems.
func goModules() []part {
	seen := map[string]part{}
	for _, t := range targets {
		args := append([]string{"list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}"}, t.pkgs...)
		cmd := exec.Command("go", args...)
		cmd.Env = append(os.Environ(), "GOOS="+t.goos, "GOARCH="+t.goarch, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			log.Fatalf("go list for %s/%s: %v", t.goos, t.goarch, err)
		}
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			name, dir, ok := strings.Cut(sc.Text(), "\t")
			if ok {
				seen[name] = part{name: name, dir: dir}
			}
		}
	}
	var out []part
	for _, p := range seen {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b part) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	return out
}

// licenses reads the license files in dir.
func licenses(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if e.IsDir() || !licenseFile.MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil {
			out = append(out, string(b))
		}
	}
	return out
}
