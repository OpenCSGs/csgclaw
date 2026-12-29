package api

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"csgclaw/internal/scionworker"
	"csgclaw/internal/utils/filebrowse"
)

type scionTaskWorkspace struct {
	assignment scionworker.Assignment
	baseline   map[string][sha256.Size]byte
}

func prepareScionWorkspace(ctx context.Context, dir, exe, token string, task scionworker.Task) (*scionTaskWorkspace, error) {
	var a scionworker.Assignment
	if json.Unmarshal([]byte(task.Prompt), &a) != nil || a.Kind != scionworker.IssueAssignment {
		a = scionworker.Assignment{}
	}
	if a.Kind != "" {
		if a.Issue <= 0 || !scionRevision.MatchString(a.Revision) || len(a.Paths) > scionWorkspaceFileLimit || scionIdentityRepoKey(a.Repository) != scionIdentityRepoKey(task.Repo) {
			return nil, errors.New("invalid Scion assignment")
		}
		for _, name := range a.Paths {
			if file, err := repositoryScionDeliveryPath(scionIssue{}, name); err != nil || file != name {
				return nil, err
			}
		}
	}
	if task.Repo == "" {
		return nil, nil
	}
	if token == "" {
		return nil, errors.New("missing Scion task credential")
	}
	// The short-lived task credential is used only by the snapshot command.
	// Keep the CLI's home outside the directory exposed to Codex.
	home, err := os.MkdirTemp(filepath.Dir(dir), "scion-archive-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	args := []string{"--endpoint", scionOrigin, "--repo", task.Repo, "archive", "--format", "tar"}
	if a.Revision != "" {
		args = append(args, a.Revision)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "SCION_TASK_TOKEN=" + token}
	for _, name := range []string{"PATH", "SYSTEMROOT", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	workspace := &scionTaskWorkspace{assignment: a, baseline: make(map[string][sha256.Size]byte)}
	err = workspace.extract(dir, stdout)
	if err != nil {
		_ = cmd.Process.Kill()
	}
	if waitErr := cmd.Wait(); err != nil || waitErr != nil {
		return nil, errors.New("could not prepare the Scion repository snapshot")
	}
	if a.Kind == "" {
		return nil, nil
	}
	return workspace, nil
}

func (w *scionTaskWorkspace) extract(dir string, input io.Reader) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	archive := tar.NewReader(io.LimitReader(input, 512<<20))
	var size int64
	for count := 0; count < 50000; count++ {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if name == "." && header.Typeflag == tar.TypeDir {
			continue
		}
		if !fs.ValidPath(name) || strings.ContainsAny(name, ":\\") || strings.Contains("/"+name+"/", "/.scion/") || strings.Contains("/"+name+"/", "/.git/") {
			return errors.New("invalid Scion archive path")
		}
		if header.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size > (256<<20)-size {
			return errors.New("unsupported Scion archive entry")
		}
		size += header.Size
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|os.FileMode(header.Mode)&0100)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, err = io.Copy(io.MultiWriter(file, hash), archive)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			return errors.New("could not extract Scion file")
		}
		w.baseline[name] = [sha256.Size]byte(hash.Sum(nil))
	}
	return errors.New("too many Scion archive entries")
}

func (w *scionTaskWorkspace) delivery(dir, verification string) (string, error) {
	paths := w.assignment.Paths
	if len(paths) == 0 {
		// Select only files the worker explicitly chose. A snapshot can also
		// contain test output and temporary files created by build tools.
		var report struct {
			Paths        []string `json:"paths"`
			Verification string   `json:"verification"`
		}
		if json.Unmarshal([]byte(verification), &report) != nil || len(report.Paths) == 0 || len(report.Paths) > scionWorkspaceFileLimit || strings.TrimSpace(report.Verification) == "" {
			return "", errors.New("expected remote delivery paths and verification")
		}
		paths, verification = report.Paths, report.Verification
	}
	result := scionworker.Delivery{Revision: w.assignment.Revision, Verification: verification}
	remaining := scionworker.MaxOutput - len(verification)
	for i, name := range paths {
		if file, err := repositoryScionDeliveryPath(scionIssue{}, name); err != nil || file != name || slices.Contains(paths[:i], name) {
			return "", errors.New("invalid Scion delivery file")
		}
		before, existed := w.baseline[name]
		file, err := filebrowse.OpenFile(dir, name)
		if len(w.assignment.Paths) > 0 && !existed && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", errors.New("missing or unsafe Scion delivery file")
		}
		info, err := file.Stat()
		if err != nil || info.Size() > 100<<20 {
			file.Close()
			return "", errors.New("invalid Scion delivery file")
		}
		hash := sha256.New()
		_, err = io.Copy(hash, io.LimitReader(file, 100<<20+1))
		if err != nil {
			file.Close()
			return "", err
		}
		if existed && before == [sha256.Size]byte(hash.Sum(nil)) {
			file.Close()
			continue
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			file.Close()
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(remaining)+1))
		file.Close()
		if err != nil || len(data) > remaining || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return "", errors.New("remote delivery requires UTF-8 text within the output limit")
		}
		remaining -= len(data)
		result.Files = append(result.Files, scionworker.File{Path: name, Content: string(data)})
	}
	raw, err := json.Marshal(result)
	if err != nil || len(result.Files) == 0 || len(raw) > scionworker.MaxOutput {
		return "", errors.New("empty or oversized Scion delivery")
	}
	return string(raw), nil
}
