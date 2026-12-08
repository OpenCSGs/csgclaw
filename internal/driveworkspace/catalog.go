package driveworkspace

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"csgclaw/internal/auth"
	"csgclaw/internal/localstore"
)

// Resource contains the saved location. IAM credentials are obtained when mounting.
type Resource struct {
	Site        string `json:"site,omitempty"`
	AccountUUID string `json:"account_uuid,omitempty"`
	Directory
	Connection
	Point            string `json:"mount_point"`
	UseServerModTime bool   `json:"use_server_modtime,omitempty"`
}

func ResourceFromOptions(opts map[string]any) (Resource, error) {
	s, err := Parse(opts)
	if err != nil {
		return Resource{}, err
	}
	if s.User == "" {
		return Resource{}, errors.New("select a Drive workspace")
	}
	return Resource{Directory: s.Directory, Connection: s.Connection, Point: s.Point, UseServerModTime: s.UseServerModTime}, nil
}

func (r Resource) Options() map[string]any {
	value := map[string]any{"address": r.Address, "user_id": r.User, "bucket": r.Bucket, "prefix": r.Prefix, "use_server_modtime": r.UseServerModTime}
	if r.Workspace != "" {
		value["workspace_name"] = r.Workspace
	}
	return map[string]any{Option: value, "local_workspace_dir": r.Point}
}

type SavedResource struct {
	Resource
	ID       string `json:"id"`
	Archived bool   `json:"archived,omitempty"`
	Legacy   bool   `json:"legacy,omitempty"`
}

const section = "cloud_drives"

func ReadResources(path string) (map[string]SavedResource, error) {
	items := map[string]SavedResource{}
	_, err := localstore.ReadSection(path, section, &items)
	return items, err
}

func defaultMountPoint(items map[string]json.RawMessage) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	pathKey := func(path string) string {
		path = filepath.Clean(path)
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			return strings.ToLower(path)
		}
		return path
	}
	reserved := make(map[string]bool, len(items))
	for _, raw := range items {
		var item Resource
		if err := json.Unmarshal(raw, &item); err != nil {
			return "", err
		}
		reserved[pathKey(item.Point)] = true
	}
	for n := 1; ; n++ {
		name := "CSGDrive"
		if n > 1 {
			name = fmt.Sprintf("CSGDrive-%d", n)
		}
		point := filepath.Join(home, name)
		if reserved[pathKey(point)] {
			continue
		}
		_, err := os.Lstat(point)
		if errors.Is(err, os.ErrNotExist) {
			return point, nil
		}
		if err != nil {
			return "", err
		}
	}
}

func ListResources(path string) ([]SavedResource, error) {
	session, err := currentSession()
	if err != nil {
		return nil, err
	}
	items, err := ReadResources(path)
	result := make([]SavedResource, 0, len(items))
	for _, item := range items {
		if !item.Archived && item.matches(session) {
			result = append(result, item)
		}
	}
	slices.SortFunc(result, func(a, b SavedResource) int { return strings.Compare(a.ID, b.ID) })
	return result, err
}

// Old configurations remain addressable by existing conversations after an edit.
func SaveResource(path, previous string, r Resource, legacy bool) (SavedResource, error) {
	var saved SavedResource
	auto := r.Point == "" && previous == ""
	err := localstore.UpdateObjectSection(path, section, func(items map[string]json.RawMessage) error {
		if r.Point == "" {
			if previous == "" {
				point, err := defaultMountPoint(items)
				if err != nil {
					return err
				}
				r.Point = point
			} else {
				raw, ok := items[previous]
				if !ok {
					return errors.New("cloud drive not found")
				}
				var existing SavedResource
				if err := json.Unmarshal(raw, &existing); err != nil {
					return err
				}
				r.Point = existing.Point
			}
		}
		normalized, err := ResourceFromOptions(r.Options())
		if err != nil {
			return err
		}
		normalized.Site = r.Site
		normalized.AccountUUID = r.AccountUUID
		data, err := json.Marshal(normalized)
		if err != nil {
			return err
		}
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		saved = SavedResource{Resource: normalized, ID: id, Legacy: legacy}
		if previous != "" && previous != id {
			if err := archiveResource(items, previous, r.User, r.Site, r.AccountUUID); err != nil {
				return err
			}
		}
		for key, raw := range items {
			var item SavedResource
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			if auto && !item.Archived {
				sameLocation := normalized
				sameLocation.Point = item.Point
				if sameLocation == item.Resource {
					saved = item
					return nil
				}
			}
			if key == id {
				saved.Legacy = saved.Legacy || item.Legacy
				continue
			}
			if !legacy && !item.Archived && samePath(item.Point, normalized.Point) {
				return errors.New("a cloud drive already uses this mount point")
			}
		}
		raw, err := json.Marshal(saved)
		if err == nil {
			items[id] = raw
		}
		return err
	})
	return saved, err
}
func archiveResource(items map[string]json.RawMessage, id, user, site, uuid string) error {
	raw, ok := items[id]
	if !ok {
		return errors.New("cloud drive not found")
	}
	var item SavedResource
	if err := json.Unmarshal(raw, &item); err != nil {
		return err
	}
	if item.User != user || item.Site != "" && (item.Site != site || item.AccountUUID != uuid) {
		return ErrAccountChanged
	}
	item.Archived = true
	raw, err := json.Marshal(item)
	if err == nil {
		items[id] = raw
	}
	return err
}
func RemoveResource(path, id string) error {
	session, err := currentSession()
	if err != nil {
		return err
	}
	return localstore.UpdateObjectSection(path, section, func(items map[string]json.RawMessage) error {
		return archiveResource(items, id, session.Account.UserID, session.Account.BaseURL, session.Account.UserUUID)
	})
}

func (r Resource) matches(s auth.Record) bool {
	return r.User == s.Account.UserID && (r.Site == "" || r.Site == s.Account.BaseURL && r.AccountUUID == s.Account.UserUUID)
}
func (r Resource) CheckAccount() error {
	session, err := currentSession()
	if err != nil {
		return err
	}
	if !r.matches(session) {
		return ErrAccountChanged
	}
	return nil
}
func (r *Resource) BindAccount() error {
	session, err := currentSession()
	if err != nil {
		return err
	}
	r.User = session.Account.UserID
	r.Workspace = r.User
	r.Site = session.Account.BaseURL
	r.AccountUUID = session.Account.UserUUID
	return nil
}
func RequireLogin() error { _, err := currentSession(); return err }
