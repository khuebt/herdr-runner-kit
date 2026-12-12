package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	renderKit  = "kit"
	renderHand = "hand"
	renderOff  = "off"
)

func renderKey(rel string) string {
	return "render." + strings.TrimSuffix(filepath.Base(rel), ".md")
}

func checkRenderOwner(key, owner string) error {
	switch owner {
	case "", renderKit, renderHand, renderOff:
		return nil
	default:
		return fmt.Errorf("%s: want kit, hand or off", key)
	}
}

func renderOwner(values map[string]string, rel string, live bool) string {
	if owner := values[renderKey(rel)]; owner != "" && owner != renderKit {
		return owner
	}
	if live && rel == RoadmapPath {
		return renderOff
	}
	return renderKit
}

func kitPaths(values map[string]string, paths []string, live bool) ([]string, error) {
	var owned []string
	for _, rel := range paths {
		key := renderKey(rel)
		if err := checkRenderOwner(key, values[key]); err != nil {
			return nil, err
		}
		if renderOwner(values, rel, live) == renderKit {
			owned = append(owned, rel)
		}
	}
	return owned, nil
}

func committedKitPaths(ctx context.Context, root string, paths []string, live bool) ([]string, error) {
	values, err := committedRenderValues(ctx, root)
	if err != nil {
		return nil, err
	}
	return kitPaths(values, paths, live)
}

func committedRenderValues(ctx context.Context, root string) (map[string]string, error) {
	values, err := CommittedProcess(ctx, root)
	if errors.Is(err, errNoFrontMatter) {
		// Earlier projects could keep a prose process standard with no settings.
		return nil, nil
	}
	return values, err
}

// HandRenderDifferences checks hand-owned records in the working tree.
func HandRenderDifferences(ctx context.Context, root string, rec Record) ([]string, error) {
	values, err := committedRenderValues(ctx, root)
	if err != nil {
		return nil, err
	}
	var differences []string
	for _, rel := range RenderedPaths {
		key := renderKey(rel)
		if err := checkRenderOwner(key, values[key]); err != nil {
			return nil, err
		}
		if renderOwner(values, rel, rec.Live()) != renderHand {
			continue
		}
		data, problem, err := readRendered(root, rel)
		if err != nil {
			return nil, err
		}
		if problem != "" {
			differences = append(differences, rel+": "+problem)
			continue
		}
		for _, difference := range handDifferences(rec, rel, data) {
			differences = append(differences, rel+": "+difference)
		}
	}
	return differences, nil
}

func readRendered(root, rel string) (data []byte, problem string, err error) {
	full := filepath.Join(root, rel)
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, "file is missing", nil
	case err != nil:
		return nil, "", fmt.Errorf("stat %s: %w", rel, err)
	case !info.Mode().IsRegular():
		return nil, "path is not a regular file", nil
	}
	data, err = os.ReadFile(full)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", rel, err)
	}
	return data, "", nil
}

func handDifferences(rec Record, rel string, data []byte) []string {
	if rel == SnapshotPath {
		actual, err := ParseSnapshot(data)
		if err != nil {
			return []string{"expected project record YAML front matter"}
		}
		want, err := Render(rec, rel)
		got, gotErr := Render(actual, rel)
		if err != nil || gotErr != nil || !bytes.Equal(got, want) {
			return []string{"project record in front matter differs"}
		}
		return nil
	}
	body := oneLine(string(data))
	names := map[string]bool{}
	for _, word := range strings.FieldsFunc(body, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	}) {
		names[word] = true
	}
	var differences []string
	switch rel {
	case DecisionsPath:
		for i, decision := range neutralRecord(rec).Decisions {
			if !strings.Contains(body, oneLine(decision.Text)) {
				differences = append(differences, fmt.Sprintf("missing decision %d (%s)", i+1, day(decision.At)))
			}
		}
	case BacklogPath:
		for _, request := range sortedRequests(rec.Requests) {
			if !names[request.Key] {
				differences = append(differences, "missing request "+request.Key)
			}
		}
		for _, item := range rec.Backlog {
			if !names[item.ID] {
				differences = append(differences, "missing backlog item "+item.ID)
			}
		}
	case RoadmapPath:
		for _, milestone := range rec.Milestones {
			if !names[milestone.ID] {
				differences = append(differences, "missing milestone "+milestone.ID)
			}
		}
	}
	return differences
}
