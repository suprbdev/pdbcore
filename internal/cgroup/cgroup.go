// Package cgroup finds the directory of the process's cgroup (v1 or v2). Like
// the Go runtime, it does not look at parent cgroups.
package cgroup

import (
	"bufio"
	"io/fs"
	"path"
	"strings"
)

// Dir returns the directory, relative to root, of the process's cgroup in the
// hierarchy with controller, and whether that is a v1 hierarchy. A v1
// hierarchy with the controller takes precedence over the v2 one. ok is false
// when no mount shows the cgroup.
func Dir(root fs.FS, controller string) (dir string, v1, ok bool) {
	group, v1, ok := find(root, controller)
	if !ok {
		return "", false, false
	}
	dir, ok = mounted(root, group, controller, v1)
	return dir, v1, ok
}

// Value returns the trimmed contents of the file name, or "" when it cannot be
// read.
func Value(root fs.FS, name string) string {
	b, err := fs.ReadFile(root, name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// find returns the path of the process's cgroup in the hierarchy Dir
// describes, and whether that is a v1 hierarchy.
func find(root fs.FS, controller string) (group string, v1, ok bool) {
	for line := range lines(root, "proc/self/cgroup") {
		f := strings.SplitN(line, ":", 3)
		switch {
		case len(f) != 3:
		case f[0] == "0":
			group, ok = f[2], true
		case hasOption(f[1], controller):
			return f[2], true, true
		}
	}
	return group, false, ok
}

// mounted returns the directory of group, relative to root, below the first
// mount of its hierarchy that shows it.
func mounted(root fs.FS, group, controller string, v1 bool) (string, bool) {
	for line := range lines(root, "proc/self/mountinfo") {
		mount, source, ok := strings.Cut(line, " - ")
		m, s := strings.Fields(mount), strings.Fields(source)
		if !ok || len(m) < 5 || len(s) < 3 {
			continue
		}
		if v1 && (s[0] != "cgroup" || !hasOption(s[2], controller)) || !v1 && s[0] != "cgroup2" {
			continue
		}
		rel, ok := below(unescape(m[3]), group)
		if !ok {
			continue
		}
		return strings.TrimPrefix(path.Join(unescape(m[4]), rel), "/"), true
	}
	return "", false
}

// below returns the path of group relative to mountRoot, the part of the
// hierarchy a mount shows, and false when the mount does not show group.
func below(mountRoot, group string) (string, bool) {
	rel := group
	if mountRoot != "/" {
		var ok bool
		if rel, ok = strings.CutPrefix(group, mountRoot); !ok || rel != "" && rel[0] != '/' {
			return "", false
		}
	}
	return rel, rel != "/.." && !strings.HasPrefix(rel, "/../")
}

func hasOption(list, option string) bool {
	for o := range strings.SplitSeq(list, ",") {
		if o == option {
			return true
		}
	}
	return false
}

// unescape decodes the octal escapes of a mountinfo path.
func unescape(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

// lines yields the lines of the file name, or none when it cannot be read.
func lines(root fs.FS, name string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		f, err := root.Open(name)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if !yield(sc.Text()) {
				return
			}
		}
	}
}
