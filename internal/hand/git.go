package hand

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// A repository in the workspace is a way out of the sandbox: git runs what its hooks
// and settings name, and the owner runs git there later, in their own shell. So in a
// repository that was there before a call:
//   - .git, and every folder on the way to it, is a mount point in the sandbox, which
//     cannot be renamed or removed: the repository stays where it is
//   - its hooks and config, and commondir and config.worktree if there, are read-only
//   - the merge refuses changes to those, and a commondir or config.worktree the call
//     made is removed after it, as git would read settings from either
//
// A repository a call makes is the task's own, and git in the sandbox runs no hooks.
// After the call its hooks are made not executable, and the settings in its config
// that could make git run a program are moved to config.held, for a person to see.

const (
	maxRepoDepth = 12
	maxRepoDirs  = 20_000 // folders read per walk
	maxRepos     = 200
)

// skipDirs hold what tools put there, not repositories anybody runs git in.
var skipDirs = map[string]bool{"node_modules": true, ".venv": true, "venv": true, "__pycache__": true, ".tox": true,
	".cache": true, ".mypy_cache": true, ".gradle": true, "target": true}

// gitFiles are what git reads, in a git folder, to decide what to run.
var gitFiles = []string{"hooks", "config", "commondir", "config.worktree"}

type repos struct {
	git     []string        // git folders, relative to the root
	has     map[string]bool // which of their gitFiles are there
	partial bool            // the walk stopped at a bound
}

// findRepos walks root for git folders. Each folder is opened from the one it is in,
// and links are not followed.
func findRepos(root string) (repos, error) {
	r := repos{has: map[string]bool{}}
	top, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return r, err
	}
	read := 0
	// inGit: rel is .git, or in its modules, where a folder with a HEAD is one of a submodule.
	var walk func(fd int, rel string, depth int, inGit bool) error
	walk = func(fd int, rel string, depth int, inGit bool) error {
		f := os.NewFile(uintptr(fd), rel)
		defer f.Close()
		if read++; read > maxRepoDirs || depth > maxRepoDepth || len(r.git) >= maxRepos {
			r.partial = true
			return nil
		}
		entries, err := f.ReadDir(-1)
		if errors.Is(err, fs.ErrPermission) {
			return nil // not ours to read
		} else if err != nil {
			return err
		}
		has := func(name string, dir bool) bool {
			return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name && e.IsDir() == dir && e.Type()&fs.ModeSymlink == 0 })
		}
		into := func(name string, depth int, inGit bool) error {
			sub, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
				return nil // gone, or changed, meanwhile
			} else if err != nil {
				return err
			}
			return walk(sub, path.Join(rel, name), depth, inGit)
		}
		if inGit && (path.Base(rel) == ".git" || has("HEAD", false)) {
			r.add(fd, rel)
			if has("modules", true) {
				return into("modules", depth+1, true)
			}
			return nil
		}
		for _, e := range entries {
			switch name := e.Name(); {
			case !e.IsDir() || skipDirs[name]:
			case name == ".git" && !inGit:
				if err := into(name, depth+1, true); err != nil {
					return err
				}
			default:
				if err := into(name, depth+1, inGit); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err = walk(top, ".", 0, false)
	sort.Strings(r.git)
	return r, err
}

// add notes a git folder, open as fd.
func (r *repos) add(fd int, git string) {
	r.git = append(r.git, git)
	for _, f := range gitFiles {
		var st unix.Stat_t
		r.has[path.Join(git, f)] = unix.Fstatat(fd, f, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	}
}

// guarded lists what a call may not change: gitFiles of every repository.
func (r repos) guarded() (out []string) {
	for _, g := range r.git {
		for _, f := range gitFiles {
			out = append(out, path.Join(g, f))
		}
	}
	return out
}

// ready gives a repository the hooks folder and config file that are made read-only,
// as git init would have.
func (r repos) ready(root string) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, g := range r.git {
		if err := dir.Mkdir(path.Join(g, "hooks"), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("git repository %s: %w", g, err)
		}
		f, err := dir.OpenFile(path.Join(g, "config"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
		} else if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("git repository %s: %w", g, err)
		}
	}
	return nil
}

// pinRepos is done in the sandbox, after the workspace is mounted at dst.
func pinRepos(dst string, git []string) error {
	var in []string
	for _, g := range git {
		in = append(in, g+"/config") // so g itself too
	}
	if err := pinAbove(dst, in...); err != nil {
		return fmt.Errorf("git repository %w", err)
	}
	for _, g := range git {
		for _, f := range gitFiles {
			if err := pin(dst, path.Join(g, f), false); err != nil && !errors.Is(err, unix.ENOENT) {
				return fmt.Errorf("git repository %s: %w", g, err)
			}
		}
	}
	return nil
}

// pinAbove pins the folders that lead to some paths, so that none can be moved.
func pinAbove(dst string, paths ...string) error {
	var dirs []string // in order, so that a folder is pinned before what is in it
	for _, p := range paths {
		for p = path.Dir(path.Clean(p)); p != "."; p = path.Dir(p) {
			dirs = append(dirs, p)
		}
	}
	sort.Strings(dirs)
	for _, d := range slices.Compact(dirs) {
		if err := pin(dst, d, true); err != nil && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("%s: %w", d, err)
		}
	}
	return nil
}

// pin makes rel, below dst, a mount point of its own, read-only unless write. A link
// on the way is refused, not followed.
func pin(dst, rel string, write bool) error {
	fd, err := openBeneath(dst, rel)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	tree, err := unix.OpenTree(fd, "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_RECURSIVE|unix.AT_EMPTY_PATH)
	if err != nil {
		return err
	}
	defer unix.Close(tree)
	if !write {
		attr := &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY | unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV}
		if err := unix.MountSetattr(tree, "", unix.AT_EMPTY_PATH|unix.AT_RECURSIVE, attr); err != nil {
			return err
		}
	}
	return unix.MoveMount(tree, "", fd, "", unix.MOVE_MOUNT_F_EMPTY_PATH|unix.MOVE_MOUNT_T_EMPTY_PATH)
}

// disarm runs after a call, on the workspace itself. It returns what it did, to be
// told.
func disarm(root string, before repos) (said []string, err error) {
	after, err := findRepos(root)
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	for _, g := range after.git {
		old := slices.Contains(before.git, g)
		for _, f := range []string{"commondir", "config.worktree"} {
			p := path.Join(g, f)
			if old && before.has[p] || !after.has[p] {
				continue
			}
			if err := dir.Remove(p); err != nil {
				return said, err
			}
			said = append(said, fmt.Sprintf("a file %s, which git would read settings from; it was removed", p))
		}
		if old {
			continue
		}
		hooks, err := offHooks(dir, path.Join(g, "hooks"))
		if err != nil {
			return said, err
		}
		for _, h := range hooks {
			said = append(said, fmt.Sprintf("a hook %s in a new repository; it will not run until a person makes it executable again", h))
		}
		keys, err := heldConfig(dir, path.Join(g, "config"))
		if err != nil {
			return said, err
		}
		if len(keys) > 0 {
			said = append(said, fmt.Sprintf("settings of a new repository that could make git run a program (%s); they were moved to %s.held for a person to see",
				strings.Join(keys, ", "), path.Join(g, "config")))
		}
	}
	return said, nil
}

// offHooks makes the hooks in a folder not executable. Samples never run.
func offHooks(dir *os.Root, hooks string) (off []string, err error) {
	entries, err := fs.ReadDir(dir.FS(), hooks)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	for _, e := range entries {
		p := path.Join(hooks, e.Name())
		fi, err := dir.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 || strings.HasSuffix(e.Name(), ".sample") {
			continue
		}
		if err := dir.Chmod(p, fi.Mode().Perm()&^0o111); err != nil {
			return off, err
		}
		off = append(off, p)
	}
	return off, nil
}

// heldConfig keeps in a config what is known to be harmless, and moves the rest to
// config.held. It returns the names of what it moved.
func heldConfig(dir *os.Root, file string) ([]string, error) {
	fi, err := dir.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return []string{"not a plain file"}, dir.Rename(file, file+".held")
	}
	f, err := dir.Open(file)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	f.Close()
	if err != nil {
		return nil, err
	}
	kept, dropped := safeConfig(b)
	if len(dropped) == 0 {
		return nil, nil
	}
	if err := replace(dir, file+".held", b, 0o600); err != nil {
		return nil, err
	}
	return dropped, replace(dir, file, kept, fi.Mode().Perm())
}

// safeKeys are settings git init, clone and everyday work write, which run nothing.
// A * stands for any subsection.
var safeKeys = []string{"core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates",
	"core.ignorecase", "core.precomposeunicode", "core.symlinks", "core.autocrlf", "core.eol",
	"extensions.objectformat", "extensions.refstorage", "user.name", "user.email", "init.defaultbranch",
	"remote.*.url", "remote.*.fetch", "branch.*.remote", "branch.*.merge", "branch.*.rebase", "pull.rebase",
	"submodule.*.url", "submodule.*.active"}

// safeConfig keeps the lines of a git config that set what is in safeKeys, and
// returns the names of the rest. What it cannot read is not kept.
func safeConfig(b []byte) (kept []byte, dropped []string) {
	var out bytes.Buffer
	section, cont := "", false
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		t := strings.TrimSpace(line)
		if cont { // the rest of a value that went on over lines
			cont = strings.HasSuffix(t, `\`)
			continue
		}
		if t == "" || t[0] == '#' || t[0] == ';' {
			out.WriteString(line + "\n")
			continue
		}
		if t[0] == '[' {
			end := strings.IndexByte(t, ']')
			section = ""
			if end > 0 {
				section = sectionOf(t[1:end])
				t = strings.TrimSpace(t[end+1:])
			}
			if section == "" {
				dropped = append(dropped, "an unreadable section")
			} else {
				out.WriteString(line[:strings.IndexByte(line, ']')+1] + "\n")
			}
			if t == "" || t[0] == '#' || t[0] == ';' {
				continue
			}
		}
		key := strings.ToLower(strings.TrimSpace(strings.SplitN(t, "=", 2)[0]))
		name := section + "." + key
		if cont = strings.HasSuffix(t, `\`); cont || section == "" || !safeKey(name) {
			dropped = append(dropped, name)
			continue
		}
		out.WriteString("\t" + t + "\n")
	}
	if sc.Err() != nil {
		dropped = append(dropped, "a line too long to read")
	}
	return out.Bytes(), dropped
}

// sectionOf reads `name`, `name "sub"` or the old `name.sub`, as name.* when it
// has a subsection. It is "" when it is neither.
func sectionOf(h string) string {
	name, sub, quoted := strings.Cut(strings.TrimSpace(h), " ")
	if quoted {
		if s := strings.TrimSpace(sub); len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
			return ""
		}
	} else if n, _, dotted := strings.Cut(name, "."); dotted {
		name, quoted = n, true
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return ""
		}
	}
	if name = strings.ToLower(name); quoted {
		return name + ".*"
	}
	return name
}

func safeKey(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) == 3 {
		name = parts[0] + ".*." + parts[2]
	} else if len(parts) != 2 {
		return false
	}
	return slices.Contains(safeKeys, name)
}
