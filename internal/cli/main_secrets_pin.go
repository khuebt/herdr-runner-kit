package cli

import (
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
}

// warnStalePin tells the user when the ak secrets pin for the adapter no
// longer matches the agent binary about to run. It only reads the trust file;
// re-pinning needs an operator at a terminal, so the kit never edits it.
// No trust file, no pin for the adapter, or an unreadable binary stays silent.
func warnStalePin(w io.Writer, adapter, binary string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	data, err := os.ReadFile(filepath.Join(home, ".agentkit", "trust.json"))
	if err != nil {
		return
	}
	var trust struct {
		Adapters map[string]secretsPin `json:"adapters"`
	}
	if json.Unmarshal(data, &trust) != nil {
		return
	}
	pin, ok := trust.Adapters[adapter]
	if !ok {
		return
	}
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return
	}
	if slices.Contains(pin.Paths, resolved) {
		sum, err := fileSHA256(resolved)
		if err != nil || sum == pin.Hash {
			return
		}
	}
	fmt.Fprintf(w, "warning: the ak secrets pin for %s is %s but the running binary is %s, so ak secrets run will fail; in a normal terminal run: ak secrets trust %s --refresh\n",
		adapter, orUnknown(pin.VersionHint), runningVersion(resolved), adapter)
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
	if v := strings.TrimSpace(string(out)); err == nil && v != "" {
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
