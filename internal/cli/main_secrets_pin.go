package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type secretsPin struct {
	Paths       []string `json:"paths"`
	Hash        string   `json:"hash"`
	VersionHint string   `json:"versionHint"`
	PinnedAt    string   `json:"pinnedAt"`
}

func secretsRefreshCommand(adapter string) string {
	return "in a normal terminal run: ak secrets trust " + adapter + " --refresh"
}

// stalePin compares the ak secrets pin for the adapter with the agent binary
// about to run. pinned is false when there is nothing to compare: no trust
// file, no pin for the adapter, an unreadable binary, or a script (ak then
// pins its interpreter). detail is empty when the pin still matches. It only
// reads files; re-pinning needs an operator at a terminal, so the kit never
// edits the trust file.
func stalePin(adapter, binary string) (detail string, pinned bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(home, ".agentkit", "trust.json"))
	if err != nil {
		return "", false
	}
	var trust struct {
		Adapters map[string]secretsPin `json:"adapters"`
	}
	if json.Unmarshal(data, &trust) != nil {
		return "", false
	}
	pin, ok := trust.Adapters[adapter]
	if !ok {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil || isScript(resolved) {
		return "", false
	}
	if slices.Contains(pin.Paths, resolved) && !changedSincePin(resolved, pin) {
		return "", true
	}
	if slices.Contains(pin.Paths, resolved) {
		if sum, err := fileSHA256(resolved); err != nil || sum == pin.Hash {
			return "", true
		}
	}
	return fmt.Sprintf("the ak secrets pin for %s is %s but the running binary is %s, so ak secrets run will fail",
		adapter, orUnknown(pin.VersionHint), runningVersion(resolved)), true
}

// warnStalePin prints the stale-pin notice for a main about to start.
func warnStalePin(w io.Writer, adapter, binary string) {
	if detail, _ := stalePin(adapter, binary); detail != "" {
		fmt.Fprintf(w, "warning: %s; %s\n", detail, secretsRefreshCommand(adapter))
	}
}

// changedSincePin is false only when the file is provably older than the pin,
// so the common start skips hashing a binary of hundreds of MB. The pin does
// not record a size, so mtime is the only cheap signal.
func changedSincePin(path string, pin secretsPin) bool {
	at, err := time.Parse(time.RFC3339Nano, pin.PinnedAt)
	if err != nil {
		return true
	}
	info, err := os.Stat(path)
	return err != nil || info.ModTime().After(at)
}

func isScript(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 2)
	_, err = io.ReadFull(f, head)
	return err == nil && bytes.Equal(head, []byte("#!"))
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func runningVersion(binary string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "--version").Output()
	if v, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); err == nil && v != "" {
		return v
	}
	return filepath.Base(binary)
}

func orUnknown(s string) string {
	if s == "" {
		return "of an unknown version"
	}
	return s
}

// checkSecretsPin is the doctor line for the claude pin; ok false means
// there is nothing to check and no line is shown.
func checkSecretsPin() (checkResult, bool) {
	path, err := exec.LookPath("claude")
	if err != nil {
		return checkResult{}, false
	}
	detail, pinned := stalePin("claude", path)
	switch {
	case !pinned:
		return checkResult{}, false
	case detail != "":
		return warn(detail, secretsRefreshCommand("claude")), true
	}
	return ok("matches the claude binary on PATH"), true
}
