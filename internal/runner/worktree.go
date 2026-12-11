package runner

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// gitOut runs git in dir and returns trimmed stdout, or "" on any failure.
func gitOut(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.WaitDelay = gitWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Toplevel returns the git top-level of dir, or "" outside git.
func Toplevel(ctx context.Context, dir string) string {
	return gitOut(ctx, dir, "rev-parse", "--show-toplevel")
}

// RepoRoot returns the main repository root of dir, even when dir is inside
// a linked worktree, or "" outside a non-bare git repository. Codex keys its
// trust on this root, and herdr creates worktrees from it.
func RepoRoot(ctx context.Context, dir string) string {
	common := gitOut(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if common == "" || filepath.Base(common) != ".git" {
		return ""
	}
	return filepath.Dir(common)
}

// BranchExists reports whether refs/heads/branch exists in the repo at root.
func BranchExists(ctx context.Context, root, branch string) bool {
	return exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// branchWorktree returns the folder of the worktree of the repository at
// root that has branch checked out, or "".
func branchWorktree(ctx context.Context, root, branch string) string {
	var wt string
	for line := range strings.SplitSeq(gitOut(ctx, root, "worktree", "list", "--porcelain"), "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			wt = path
		} else if line == "branch refs/heads/"+branch {
			return wt
		}
	}
	return ""
}

// takenBranchError refuses a new worktree on branch, which already exists
// in the repository at root, and names how to continue on it.
func takenBranchError(ctx context.Context, root, branch string) error {
	if wt := branchWorktree(ctx, root, branch); wt != "" {
		return fmt.Errorf("branch %s already exists in %s, checked out in %s; to continue on it, spawn with --no-worktree --cwd %s", branch, root, wt, wt)
	}
	return fmt.Errorf("branch %s already exists in %s; pick another --branch, or check it out in a worktree and spawn with --no-worktree --cwd <that worktree>", branch, root)
}

// defaultBase is the ref a new worktree branch starts from without --base:
// origin's default branch as last fetched, such as origin/main, so neither a
// stale local main nor the main checkout's branch leaks into the task; else
// the local main or master; else HEAD.
func defaultBase(ctx context.Context, root string) string {
	return cmp.Or(defaultBranch(ctx, root), "HEAD")
}

// RecentBranches returns up to n local branches of the repo at root, most
// recently committed first. It skips skip and, when prefix is not empty,
// the kit's own branches that start with prefix, so what is left shows the
// repository's naming convention.
func RecentBranches(ctx context.Context, root, prefix, skip string, n int) []string {
	out := gitOut(ctx, root, "for-each-ref", "--sort=-committerdate", "--count=15",
		"--format=%(refname:short)", "refs/heads")
	var names []string
	for name := range strings.FieldsSeq(out) {
		if len(names) == n {
			break
		}
		if name == skip || (prefix != "" && strings.HasPrefix(name, prefix)) {
			continue
		}
		names = append(names, name)
	}
	return names
}

// Slug turns text into a short lowercase branch-safe word list of at most
// maxLen characters, cut after a whole word when one fits. Accents are
// dropped first, so "Sửa lỗi đăng nhập" becomes "sua-loi-dang-nhap".
func Slug(text string, maxLen int) string {
	var b strings.Builder
	dash := false
	for _, r := range foldAccents(strings.ToLower(text)) {
		if b.Len() > maxLen {
			break
		}
		if r >= unicode.MaxASCII || (!unicode.IsLetter(r) && !unicode.IsDigit(r)) {
			dash = true
			continue
		}
		if dash && b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
		dash = false
	}
	s := b.String()
	if len(s) <= maxLen {
		return s
	}
	cut := s[:maxLen]
	if s[maxLen] != '-' {
		if i := strings.LastIndexByte(cut, '-'); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.Trim(cut, "-")
}

// BranchName returns prefix + "<id>-<slug>", such as "hrk/t3-fix-login".
func BranchName(prefix, id, title string) string {
	if s := Slug(title, 32); s != "" {
		return prefix + id + "-" + s
	}
	return prefix + id
}

// TitleFrom derives a short title from a prompt: its first line, cut to
// about 48 characters at a word boundary.
func TitleFrom(prompt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	words := strings.Fields(line)
	var b strings.Builder
	for _, w := range words {
		if b.Len()+len(w)+1 > 48 && b.Len() > 0 {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
	return b.String()
}

// foldAccents removes combining marks after canonical decomposition, and maps
// the letters that do not decompose.
func foldAccents(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r == 'đ':
			b.WriteRune('d')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
