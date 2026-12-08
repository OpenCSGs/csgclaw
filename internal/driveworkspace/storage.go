// Package driveworkspace connects local agent workspaces to OpenCSG Drive.
package driveworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"csgclaw/internal/auth"
)

const Option = "drive_workspace"
const defaultIAM = "http://39.96.215.211:82"
const defaultS3 = "http://39.96.215.211:81"

type Directory struct {
	Bucket string `json:"bucket"`
	Prefix string `json:"prefix"`
}

type Selection struct {
	Directory
	Connection
	Point            string
	UseServerModTime bool
}

func Parse(options map[string]any) (Selection, error) {
	value := options[Option]
	if value == nil || value == "" {
		return Selection{}, nil
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return Selection{}, errors.New("invalid Drive workspace")
	}
	for k := range obj {
		switch k {
		case "address", "user_id", "workspace_name", "key_ref", "bucket", "prefix", "use_server_modtime":
		default:
			return Selection{}, errors.New("invalid Drive workspace")
		}
	}
	address, err := DefaultAddress()
	if input, exists := obj["address"]; exists {
		raw, _ := input.(string)
		address, err = iamAddress(raw)
	}
	if err != nil {
		return Selection{}, err
	}
	user, _ := obj["user_id"].(string)
	bucket, _ := obj["bucket"].(string)
	workspace, _ := obj["workspace_name"].(string)
	if _, exists := obj["workspace_name"]; exists && !validDirectory(workspace, "") {
		return Selection{}, ErrWorkspaceName
	}
	if legacyRef, _ := obj["key_ref"].(string); workspace == "" && legacyRef != "" {
		// The old key-based profile already contains its provisioned bucket.
		workspace = bucket
	}
	prefix, ok := obj["prefix"].(string)
	point, _ := options["local_workspace_dir"].(string)
	if user == "" || !ok || !validDirectory(bucket, prefix) {
		return Selection{}, errors.New("select a Drive bucket and directory")
	}
	if !filepath.IsAbs(point) || filepath.Dir(filepath.Clean(point)) == filepath.Clean(point) {
		return Selection{}, errors.New("select an absolute mount directory below the filesystem root")
	}
	useServerModTime, ok := obj["use_server_modtime"].(bool)
	if _, present := obj["use_server_modtime"]; present && !ok {
		return Selection{}, errors.New("use_server_modtime must be a boolean")
	}
	return Selection{Directory: Directory{bucket, strings.TrimSuffix(prefix, "/")}, Connection: Connection{Address: address, User: user, Workspace: workspace}, Point: filepath.Clean(point), UseServerModTime: useServerModTime}, nil
}

func validDirectory(bucket, prefix string) bool {
	if bucket == "" || strings.ContainsAny(bucket, "/\\:\x00") || bucket == "." || bucket == ".." {
		return false
	}
	if prefix == "" {
		return true
	}
	prefix = strings.TrimSuffix(prefix, "/")
	return prefix != "" && !strings.HasPrefix(prefix, "/") && prefix != "." && prefix != ".." && !strings.HasPrefix(prefix, "../") && !strings.ContainsAny(prefix, "\\\x00") && path.Clean(prefix) == prefix
}

type account struct {
	User   string `json:"user_id"`
	Bucket string `json:"bucket"`
	Shares []struct {
		Bucket     string `json:"bucket"`
		Path       string `json:"path"`
		Kind       string `json:"type"`
		Permission string `json:"permission"`
	} `json:"received_shares"`
	Credentials struct {
		Key    string `json:"access_key_id"`
		Secret string `json:"secret_access_key"`
	} `json:"credentials"`
	s3 string
}

func setting(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return strings.TrimRight(v, "/")
	}
	return fallback
}

func currentSession() (auth.Record, error) {
	store, err := auth.DefaultStore()
	if err != nil {
		return auth.Record{}, err
	}
	record, found, err := store.Load()
	if err != nil {
		return auth.Record{}, err
	}
	status := record.Status()
	if !found || !status.Authenticated || status.UserID == "" {
		return auth.Record{}, ErrLoginRequired
	}
	site := strings.TrimRight(status.BaseURL, "/")
	hub := setting("CSGCLAW_DRIVE_HUB_URL", "")
	if (hub != "" && site != hub) || (hub == "" && site != auth.DefaultCSGHubBaseURL && site != auth.StageCSGHubBaseURL) {
		return auth.Record{}, ErrLoginSite
	}
	return record, nil
}

func Connect(ctx context.Context, address, workspace string) (Listing, error) {
	return Browse(ctx, BrowseRequest{Address: address, Workspace: workspace})
}

var iamClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func loadIAM(ctx context.Context, address, workspace string, session auth.Record) (account, error) {
	token, err := driveBearer(address, workspace, session)
	if err != nil {
		return account{}, err
	}
	s3, err := s3Address(address)
	if err != nil {
		return account{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/opencsg/v1/getinfo?"+url.Values{"user_id": {workspace}}.Encode(), nil)
	if err != nil {
		return account{}, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := iamClient.Do(req)
	if err != nil {
		return account{}, errors.New("drive_iam_unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return account{}, ErrDriveDenied
	}
	if res.StatusCode != http.StatusOK {
		return account{}, fmt.Errorf("Drive IAM returned HTTP %d", res.StatusCode)
	}
	var a account
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&a); err != nil || a.User != workspace || !validDirectory(a.Bucket, "") || a.Credentials.Key == "" || a.Credentials.Secret == "" {
		return account{}, errors.New("invalid Drive IAM account response")
	}
	a.s3 = s3
	return a, nil
}

func (a account) roots() []Directory {
	roots := []Directory{{a.Bucket, ""}}
	for _, s := range a.Shares {
		if s.Kind == "directory" && s.Permission == "rw" && validDirectory(s.Bucket, s.Path) {
			roots = append(roots, Directory{s.Bucket, strings.TrimSuffix(s.Path, "/")})
		}
	}
	return roots
}

func (a account) allows(d Directory) bool {
	if !validDirectory(d.Bucket, d.Prefix) {
		return false
	}
	for _, root := range a.roots() {
		if d.Bucket == root.Bucket && (root.Prefix == "" || d.Prefix == root.Prefix || strings.HasPrefix(d.Prefix, root.Prefix+"/")) {
			return true
		}
	}
	return false
}

func executable() (string, error) {
	name := "rclone"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		if target, err := filepath.EvalSymlinks(exe); err == nil {
			exe = target
		}
		bundled := filepath.Join(filepath.Dir(exe), name)
		if st, err := os.Stat(bundled); err == nil && st.Mode().IsRegular() {
			return bundled, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New("drive_rclone_missing")
}

func (a account) environment() []string {
	// A host rclone configuration may reference unrelated storage or enable logging.
	env := make([]string, 0)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "RCLONE_") {
			env = append(env, entry)
		}
	}
	return append(env, "RCLONE_CONFIG="+os.DevNull, "RCLONE_CONFIG_DRIVE_TYPE=s3", "RCLONE_CONFIG_DRIVE_PROVIDER=Other", "RCLONE_CONFIG_DRIVE_REGION=us-east-1", "RCLONE_CONFIG_DRIVE_FORCE_PATH_STYLE=true", "RCLONE_CONFIG_DRIVE_NO_CHECK_BUCKET=true", "RCLONE_CONFIG_DRIVE_DIRECTORY_MARKERS=true", "RCLONE_CONFIG_DRIVE_ENDPOINT="+a.s3, "RCLONE_CONFIG_DRIVE_ACCESS_KEY_ID="+a.Credentials.Key, "RCLONE_CONFIG_DRIVE_SECRET_ACCESS_KEY="+a.Credentials.Secret)
}

func (d Directory) remote() string { return "drive:" + path.Join(d.Bucket, d.Prefix) }

type Listing struct {
	Workspace string      `json:"workspace_name"`
	User      string      `json:"user_id"`
	Roots     []Directory `json:"roots"`
	Children  []string    `json:"children"`
	Platform  string      `json:"platform"`
}

func (a account) listing(user, workspace string) Listing {
	return Listing{User: user, Workspace: workspace, Roots: a.roots(), Children: []string{}, Platform: runtime.GOOS}
}

type BrowseRequest struct {
	Address   string `json:"address"`
	Workspace string `json:"user_id"`
	Directory
}

func Browse(ctx context.Context, d BrowseRequest) (Listing, error) {
	session, err := currentSession()
	if err != nil {
		return Listing{}, err
	}
	d.Workspace = strings.TrimSpace(d.Workspace)
	if d.Workspace == "" {
		d.Workspace = session.Account.UserID
	}
	if !validDirectory(d.Workspace, "") {
		return Listing{}, ErrWorkspaceName
	}
	if d.Address == "" {
		d.Address, err = DefaultAddress()
	} else {
		d.Address, err = iamAddress(d.Address)
	}
	if err != nil {
		return Listing{}, err
	}
	a, err := loadIAM(ctx, d.Address, d.Workspace, session)
	if err != nil {
		return Listing{}, err
	}
	listing := a.listing(session.Account.UserID, d.Workspace)
	if d.Bucket == "" && d.Prefix == "" {
		return listing, nil
	}
	if !a.allows(d.Directory) {
		return Listing{}, ErrUnexpectedBucket
	}
	exe, err := executable()
	if err != nil {
		return Listing{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "lsjson", "--dirs-only", "--no-modtime", "--no-mimetype", d.remote())
	cmd.Env = a.environment()
	data, err := cmd.Output()
	if err != nil {
		return Listing{}, errors.New("drive_list_failed")
	}
	var entries []struct {
		Name  string
		IsDir bool
	}
	if err = json.Unmarshal(data, &entries); err != nil {
		return Listing{}, errors.New("drive_list_failed")
	}
	for _, entry := range entries {
		if entry.IsDir && !strings.Contains(entry.Name, "/") && validDirectory(d.Bucket, entry.Name) {
			listing.Children = append(listing.Children, entry.Name)
		}
	}
	return listing, nil
}
