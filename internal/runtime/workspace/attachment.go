package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"csgclaw/internal/agentengine/contract"
)

var safeInputNamePattern = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// CopyVerifiedInput publishes an attachment in a private turn directory only after verifying its digest.
func CopyVerifiedInput(ctx context.Context, root *os.Root, workspace, turnDir string, index int, input contract.InputFile) (string, error) {
	if input.Resolved == nil {
		return "", fmt.Errorf("input file %q is unresolved", input.ID)
	}
	source, err := input.Resolved.Open(ctx)
	if err != nil {
		return "", fmt.Errorf("open input file %q: %w", input.Resolved.Name, err)
	}
	defer source.Close()
	name := fmt.Sprintf("%03d-%s-%s", index, safeInputName(input.ID), safeInputName(filepath.Base(input.Resolved.Name)))
	destination := filepath.Join(turnDir, name)
	suffix, err := randomInputSuffix()
	if err != nil {
		return "", fmt.Errorf("create Runtime-local input name %q: %w", input.Resolved.Name, err)
	}
	temporary := destination + ".tmp-" + suffix
	target, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create Runtime-local input %q: %w", input.Resolved.Name, err)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(target, hash), source)
	closeErr := target.Close()
	if copyErr != nil || closeErr != nil {
		_ = root.Remove(temporary)
		return "", fmt.Errorf("copy input file %q: %v", input.Resolved.Name, errors.Join(copyErr, closeErr))
	}
	actualHash := fmt.Sprintf("%x", hash.Sum(nil))
	if !strings.EqualFold(actualHash, strings.TrimSpace(input.Resolved.SHA256)) {
		_ = root.Remove(temporary)
		return "", fmt.Errorf("input file %q SHA-256 does not match", input.Resolved.Name)
	}
	if err := root.Rename(temporary, destination); err != nil {
		_ = root.Remove(temporary)
		return "", fmt.Errorf("activate Runtime-local input %q: %w", input.Resolved.Name, err)
	}
	return filepath.Join(workspace, destination), nil
}

// MakeInputDir creates a unique workspace-relative directory for a single turn.
func MakeInputDir(root *os.Root, parent string, turnID contract.TurnID) (string, error) {
	prefix := safeInputName(string(turnID)) + "-"
	for range 100 {
		suffix, err := randomInputSuffix()
		if err != nil {
			return "", err
		}
		name := filepath.Join(parent, prefix+suffix)
		if err := root.Mkdir(name, 0o700); err == nil {
			return name, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("create unique Runtime-local input directory")
}

func randomInputSuffix() (string, error) {
	value := make([]byte, 8)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func safeInputName(value string) string {
	value = safeInputNamePattern.ReplaceAllString(strings.TrimSpace(value), "_")
	value = strings.Trim(value, "._-")
	if value == "" {
		return "input"
	}
	if len(value) > 80 {
		return value[:80]
	}
	return value
}
