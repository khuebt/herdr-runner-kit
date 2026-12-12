package project

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"slices"
	"strings"
)

// requestCards looks up a ticket in the checkout's layout, the default
// layout and any layout still recorded on the base branches.
type requestCards struct {
	root           string
	dirs, refs     []string
	branches       []string
	listedBranches bool
}

type requestCard struct {
	rel, ref, blob string
	data           []byte
}

const workingCard = "the checkout"

func newRequestCards(ctx context.Context, root string, layout RequestLayout, base string) *requestCards {
	c := &requestCards{root: root, dirs: []string{layout.Dir(), RequestsDir}, refs: []string{"HEAD"}}
	if base != "" {
		c.refs = append(c.refs, base, "origin/"+base)
		for _, ref := range c.refs[1:] {
			c.addLayoutAt(ctx, ref)
		}
	}
	return c
}

func (c *requestCards) addLayoutAt(ctx context.Context, ref string) {
	data, _, err := readRequestBlob(ctx, c.root, ref, ProcessPath)
	if err != nil || data == nil {
		return
	}
	values, err := ParseProcess(data)
	if err != nil {
		return
	}
	if layout, err := requestLayout(values); err == nil && !slices.Contains(c.dirs, layout.Dir()) {
		c.dirs = append(c.dirs, layout.Dir())
	}
}

func (c *requestCards) paths(q Request) []string {
	paths := []string{c.dirs[0] + "/" + q.Key + ".md"}
	if dir := path.Dir(q.Card); path.Base(q.Card) == q.Key+".md" {
		if layout, err := requestLayout(map[string]string{RequestsKey: dir}); err == nil {
			if rel := layout.RequestCardPath(q.Key); rel != paths[0] {
				paths = append(paths, rel)
			}
		}
	}
	for _, dir := range c.dirs[1:] {
		rel := dir + "/" + q.Key + ".md"
		if !slices.Contains(paths, rel) {
			paths = append(paths, rel)
		}
	}
	return paths
}

func (c *requestCards) at(ctx context.Context, key, ref string, paths []string) requestCard {
	for _, rel := range paths {
		if data, blob, err := readRequestBlob(ctx, c.root, ref, rel); err == nil && blob != "" && frontMatterValue(data, "key") == key {
			return requestCard{rel: rel, ref: ref, blob: blob, data: data}
		}
	}
	return requestCard{}
}

func (c *requestCards) find(ctx context.Context, q Request, working bool) requestCard {
	paths := c.paths(q)
	for _, ref := range c.refs {
		if card := c.at(ctx, q.Key, ref, paths); card.ref != "" {
			return card
		}
	}
	if working {
		for _, rel := range paths {
			if checkRequestFolders(c.root, path.Dir(rel)) != nil {
				continue
			}
			if data, found, err := readRepoFile(c.root, rel); err == nil && found && frontMatterValue(data, "key") == q.Key {
				return requestCard{rel: rel, ref: workingCard, data: data}
			}
		}
	}
	// A layout change on another branch can race with a card committed
	// at the old path. Keep its path and tell the user where to get it.
	if len(paths) > 1 {
		if !c.listedBranches {
			out, _ := git(ctx, c.root, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads")
			c.branches = strings.Fields(out)
			c.listedBranches = true
		}
		for _, ref := range c.branches {
			if !slices.Contains(c.refs, ref) {
				if card := c.at(ctx, q.Key, ref, paths[1:]); card.ref != "" {
					return card
				}
			}
		}
	}
	return requestCard{rel: paths[0]}
}

type workCard struct {
	// source is a pinned Git object for a card committed off the runner's
	// base. keep means the worktree already starts with its own card.
	source string
	keep   bool
}

func (c *requestCards) forWork(ctx context.Context, existing requestCard, key, base string) (workCard, []byte, error) {
	rel := existing.rel
	if err := checkRequestFolderAt(ctx, c.root, base, path.Dir(rel)); err != nil {
		return workCard{}, nil, err
	}
	if data, blob, err := readRequestBlob(ctx, c.root, base, rel); err != nil {
		return workCard{}, nil, err
	} else if blob != "" {
		return workCard{keep: true}, data, checkCardKey(key, "the card "+rel+" on "+base, data)
	}
	for _, ref := range c.refs {
		if ref != base && refHolding(ctx, c.root, rel, ref) != "" {
			data, _, err := readRequestBlob(ctx, c.root, ref, rel)
			if err != nil {
				return workCard{}, nil, err
			}
			if err := checkCardKey(key, "the card "+rel+" on "+ref, data); err != nil {
				return workCard{}, nil, err
			}
		}
	}
	if err := checkRequestIgnore(ctx, c.root, rel, true); err != nil {
		return workCard{}, nil, err
	}
	if existing.ref == workingCard {
		if err := checkCard(key, "the card "+rel, existing.data); err != nil {
			return workCard{}, nil, err
		}
	}
	return workCard{source: existing.blob}, existing.data, nil
}

func (l RequestLayout) checkIgnored(ctx context.Context, root string) error {
	if l.dir == "" {
		return nil
	}
	return checkRequestIgnore(ctx, root, l.Dir()+"/", true)
}

// checkRequestIgnore reports the matching rule, including rules for
// folders that do not exist yet and rules outside the repository.
func checkRequestIgnore(ctx context.Context, root, rel string, noIndex bool) error {
	args := []string{"-C", root, "check-ignore", "-v", "-z", "--stdin"}
	if noIndex {
		args = append(args, "--no-index")
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdin = strings.NewReader(rel + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: git check-ignore %s: %w", RequestsKey, rel, err)
	}
	fields := strings.Split(string(out), "\x00")
	if len(fields) < 5 {
		return fmt.Errorf("%s: unexpected git check-ignore output for %s", RequestsKey, rel)
	}
	if strings.HasPrefix(fields[2], "!") {
		return nil
	}
	return fmt.Errorf("%s: git ignores %s (%s)", RequestsKey, rel, strings.Join(fields[:3], ":"))
}

func checkRequestFolderAt(ctx context.Context, root, ref, dir string) error {
	for ; dir != "."; dir = path.Dir(dir) {
		kind, err := git(ctx, root, "cat-file", "-t", ref+":"+dir)
		if err == nil {
			if kind != "tree" {
				return fmt.Errorf("%s: %s must be a directory on %s", RequestsKey, dir, ref)
			}
			break
		}
	}
	return nil
}

func requestCardLinks(ctx context.Context, root string, rec Record, values map[string]string) (map[string]string, error) {
	if len(rec.Requests) == 0 {
		return nil, nil
	}
	layout, err := requestLayout(values)
	if err != nil {
		return nil, err
	}
	base, _ := liveBase(ctx, root, rec.Name, values)
	lookup := newRequestCards(ctx, root, layout, base)
	cards := make(map[string]string, len(rec.Requests))
	for _, q := range rec.Requests {
		cards[q.Key] = lookup.find(ctx, q, true).rel
	}
	return cards, nil
}

// readRequestBlob reads a regular file from a tree and retains its object ID
// so a queued runner can use the same card even if the source ref moves.
func readRequestBlob(ctx context.Context, root, ref, rel string) (data []byte, blob string, err error) {
	out, err := git(ctx, root, "ls-tree", ref, "--", rel)
	if err != nil || out == "" {
		return nil, "", err
	}
	meta, _, _ := strings.Cut(out, "\t")
	f := strings.Fields(meta)
	if len(f) != 3 || f[1] != "blob" || (f[0] != "100644" && f[0] != "100755") {
		return nil, "", fmt.Errorf("%s is committed as something other than a regular file; the kit reads it only as one", rel)
	}
	data, err = exec.CommandContext(ctx, "git", "-C", root, "cat-file", "blob", f[2]).Output()
	if err != nil {
		return nil, "", fmt.Errorf("git cat-file %s: %w", rel, err)
	}
	return data, f[2], nil
}

func checkCardKey(key, label string, data []byte) error {
	if got := frontMatterValue(data, "key"); got != key {
		return fmt.Errorf("%s names key %q, not %s", label, clip(got, 20), key)
	}
	return nil
}
