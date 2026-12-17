package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Debug, when true, prints every Git command Markline runs to standard
// error with how long it took. Turned on by --debug or MARKLINE_DEBUG=1.
var Debug bool

// git runs a git command in dir and returns its trimmed standard output.
// On failure the error includes git's own message, so users can read it.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	if Debug {
		fmt.Fprintf(os.Stderr, "[debug] git %s  (in %s, %dms, ok=%v)\n", strings.Join(args, " "), dir, time.Since(start).Milliseconds(), err == nil)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

// FindRoot returns the top folder of the repository's main working tree,
// even when called from inside a change's worktree. The ledger always
// lives in the main working tree.
func FindRoot(dir string) (string, error) {
	common, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", errors.New("this folder is not inside a Git repository (run `git init` first)")
	}
	common = filepath.Clean(common)
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("unsupported repository layout (git dir is %s); Markline needs a normal repo with a .git folder", common)
	}
	return filepath.Dir(common), nil
}

// gitCommonDir returns the absolute path of the shared .git folder.
func gitCommonDir(root string) (string, error) {
	return git(root, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

func currentBranch(dir string) (string, error) {
	b, err := git(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", errors.New("HEAD is detached; check out a branch first")
	}
	return b, nil
}

func headSHA(dir string) (string, error) {
	sha, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", errors.New("the repository has no commits yet; make a first commit before starting a change")
	}
	return sha, nil
}

// dirtyPaths lists changed or untracked paths in dir, skipping the ledger folder.
func dirtyPaths(dir string) ([]string, error) {
	out, err := git(dir, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range splitLines(out) {
		if len(line) < 4 {
			continue
		}
		p := strings.Trim(line[3:], "\"")
		if i := strings.Index(p, " -> "); i >= 0 {
			p = p[i+4:]
		}
		if isLedgerPath(p) {
			continue
		}
		paths = append(paths, p)
	}
	return paths, nil
}

func isLedgerPath(p string) bool {
	p = filepath.ToSlash(p)
	return p == LedgerDir || strings.HasPrefix(p, LedgerDir+"/")
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// GitVersion returns the installed Git version, e.g. "2.43.0".
func GitVersion() (string, error) {
	out, err := git(".", "--version")
	if err != nil {
		return "", errors.New("git is not installed or not on PATH")
	}
	v := strings.TrimPrefix(out, "git version ")
	return strings.Fields(v + " ")[0], nil
}

// GitVersionOK reports whether a Git version is new enough (2.31+).
func GitVersionOK(v string) bool {
	var major, minor int
	fmt.Sscanf(v, "%d.%d", &major, &minor)
	return major > 2 || (major == 2 && minor >= 31)
}

// CurrentBranch returns the branch checked out in dir.
func CurrentBranch(dir string) (string, error) { return currentBranch(dir) }
