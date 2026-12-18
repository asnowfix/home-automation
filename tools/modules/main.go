// Command modules works on the Go modules listed in go.work (#359), using only the Go
// toolchain, so it runs the same on every OS.
//
//	go run ./tools/modules check   fail if a library module depends on the root module
//	go run ./tools/modules tidy    upgrade third-party dependencies in every module
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const repoPrefix = "github.com/asnowfix/home-automation"

type module struct {
	Path string // module path
	Dir  string // directory, relative to the repository root
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: modules check|tidy")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "check":
		err = check()
	case "tidy":
		err = tidy()
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run executes go in dir with GOWORK=off, so sibling modules resolve through their
// replace directives, as in a standalone build.
func run(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: go %s: %w\n%s", dir, strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

// modules lists the workspace modules, root first.
func modules() ([]module, error) {
	out, err := exec.Command("go", "work", "edit", "-json").Output()
	if err != nil {
		return nil, fmt.Errorf("go work edit -json: %w", err)
	}
	var work struct{ Use []struct{ DiskPath string } }
	if err := json.Unmarshal(out, &work); err != nil {
		return nil, err
	}
	var mods []module
	for _, u := range work.Use {
		path, err := run(u.DiskPath, "list", "-m")
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{Path: strings.TrimSpace(path), Dir: u.DiskPath})
	}
	return mods, nil
}

// check fails if any library module (all but the root, ".") depends on the root module,
// directly or through another library.
func check() error {
	mods, err := modules()
	if err != nil {
		return err
	}
	var root string
	for _, m := range mods {
		if m.Dir == "." {
			root = m.Path
		}
	}
	if root == "" {
		return fmt.Errorf("go.work has no root module")
	}
	failed := false
	for _, m := range mods {
		if m.Dir == "." {
			continue
		}
		out, err := run(m.Dir, "list", "-deps", "-test", "-f", "{{with .Module}}{{.Path}}{{end}}", "./...")
		if err != nil {
			return err
		}
		for _, dep := range strings.Fields(out) {
			if dep == root {
				fmt.Fprintf(os.Stderr, "boundary violation: %s depends on the root module %s\n", m.Dir, root)
				failed = true
				break
			}
		}
	}
	if failed {
		return fmt.Errorf("library modules must not import the root module")
	}
	fmt.Println("boundaries ok: no library module depends on the root module")
	return nil
}

// tidy upgrades the third-party dependencies of every module, then tidies it. The repo's
// own modules are left out of `go get -u`, which would rewrite their placeholder
// versions to pseudo-versions.
func tidy() error {
	mods, err := modules()
	if err != nil {
		return err
	}
	for _, m := range mods {
		fmt.Println("==", m.Dir)
		out, err := run(m.Dir, "list", "-m", "-f", "{{if and (not .Main) (not .Indirect)}}{{.Path}}{{end}}", "all")
		if err != nil {
			return err
		}
		var deps []string
		for _, d := range strings.Fields(out) {
			if !strings.HasPrefix(d, repoPrefix) {
				deps = append(deps, d)
			}
		}
		if len(deps) > 0 {
			if _, err := run(m.Dir, append([]string{"get", "-u"}, deps...)...); err != nil {
				return err
			}
		}
		if _, err := run(m.Dir, "mod", "tidy"); err != nil {
			return err
		}
	}
	return nil
}
