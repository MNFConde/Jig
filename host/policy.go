package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jig/command"
	"jig/workflow"
)

var (
	errBinding = errors.New("workspace binding unavailable")
	errDenied  = errors.New("capability unavailable")
)

type policy struct {
	dir, binding string
	allow        [][]string
}

func (p policy) bound() bool {
	dir, err := filepath.EvalSymlinks(p.dir)
	if err != nil || dir != p.dir {
		return false
	}
	key, err := identity(dir)
	return err == nil && key == p.binding
}

func (p policy) validate(d workflow.Definition) error {
	if !p.bound() || d.Simulation != "" || d.Model != nil {
		return errDenied
	}
	for _, n := range d.Nodes {
		if n.Kind == workflow.KindCommand && !p.allowed(n.Argv) {
			return errDenied
		}
	}
	return nil
}

func (p policy) allowed(argv []string) bool {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) || !slices.ContainsFunc(p.allow, func(row []string) bool { return slices.Equal(row, argv) }) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(argv[0])
	if err != nil || resolved != argv[0] {
		return false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return false
	}
	for _, arg := range argv[1:] {
		// Treat option values as paths too. Unknown absolute paths, traversal
		// and symlinks are rejected even if the argv was explicitly listed.
		if _, v, ok := strings.Cut(arg, "="); ok {
			arg = v
		}
		if arg == "" {
			continue
		}
		if !filepath.IsLocal(arg) || strings.Contains(arg, "\\") {
			return false
		}
		path := p.dir
		for _, part := range strings.Split(arg, "/") {
			if part == ".." {
				return false
			}
			path = filepath.Join(path, part)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				return false
			}
		}
	}
	return true
}

func (p policy) execute(ctx context.Context, dir string, node workflow.Node) (workflow.CommandResult, error) {
	if dir != p.dir || !p.bound() || !p.allowed(node.Argv) {
		return workflow.CommandResult{ExitCode: -1}, errDenied
	}
	return command.Execute(ctx, command.Spec{Argv: node.Argv, TimeoutMS: node.TimeoutMS, WorkDir: dir, Env: []string{"PATH=/usr/bin:/bin"}})
}
