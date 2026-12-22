package installstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/jsonfile"
	"csgclaw/internal/utils/filebrowse"
)

const lockFileName = ".skillhub-lock.json"

var ErrInvalidRecords = errors.New("invalid local skill installation records")

// CanRecoverRecords limits automatic repair to malformed JSON. A valid file
// with an unfamiliar schema may belong to a different application version.
func CanRecoverRecords(err error) bool {
	var syntax *json.SyntaxError
	return errors.Is(err, ErrInvalidRecords) && errors.As(err, &syntax)
}

func IsRecordsFile(name string) bool { return name == lockFileName }

// Serialize callers in this process; the OS file lock also covers other processes.
var installRecordsMu sync.Mutex

type Record struct {
	Source         string    `json:"source,omitempty"`
	SourceURL      string    `json:"source_url,omitempty"`
	Registry       string    `json:"registry,omitempty"` // Older CLI records; new installs use SourceURL.
	Ref            string    `json:"ref,omitempty"`
	RemotePath     string    `json:"remote_path,omitempty"`
	Commit         string    `json:"commit,omitempty"`
	SkippedVersion string    `json:"skipped_version,omitempty"`
	Slug           string    `json:"slug"`
	Version        string    `json:"version"`
	InstalledAt    time.Time `json:"installed_at"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
	SHA256         string    `json:"sha256,omitempty"`
}

const (
	SourceBuiltin    = "builtin"
	SourceLocal      = "local"
	SourceMarket     = "market"
	SourceUnknown    = "unknown"
	SourceDiscovered = "discovered"
)

func (r Record) SourceKind() string {
	switch r.Source {
	case SourceBuiltin, SourceLocal, SourceMarket, SourceDiscovered:
		return r.Source
	case "":
		// Recognize full source URLs and older CLI records without an explicit source.
		if r.Registry != "" || r.SourceURL != "" {
			return SourceMarket
		}
	}
	return SourceUnknown
}

type lockFile struct {
	Skills map[string]Record `json:"skills"`
}

func readLockFile(skillsRoot string) (lockFile, error) {
	path := lockFilePath(skillsRoot)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return lockFile{Skills: map[string]Record{}}, nil
		}
		return lockFile{}, fmt.Errorf("read skill lock file: %w", err)
	}
	var payload lockFile
	if err := json.Unmarshal(jsonfile.TrimUTF8BOM(data), &payload); err != nil {
		return lockFile{}, fmt.Errorf("%w: decode skill lock file: %w", ErrInvalidRecords, err)
	}
	if payload.Skills == nil {
		payload.Skills = map[string]Record{}
	}
	return payload, nil
}

// RecoverInvalidRecords preserves the original bytes before rebuilding a
// damaged global index. An unknown origin cannot authorize an overwrite.
func RecoverInvalidRecords(root string) error {
	installRecordsMu.Lock()
	defer installRecordsMu.Unlock()
	lock, err := acquireRecordsLock(root, false)
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	_, err = readLockFile(root)
	if !errors.Is(err, ErrInvalidRecords) {
		return err
	}
	if !CanRecoverRecords(err) {
		return fmt.Errorf("back up the skills directory and repair or restore %s from a compatible backup: %w", lockFileName, err)
	}
	path := lockFilePath(root)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrInvalidRecords
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Valid(jsonfile.TrimUTF8BOM(data)) {
		return ErrInstallationChanged
	}
	backup, err := os.CreateTemp(root, ".skillhub-lock.json.invalid-*")
	if err != nil {
		return err
	}
	_, err = backup.Write(data)
	if err = errors.Join(err, backup.Sync(), backup.Close()); err != nil {
		return err
	}
	if err := writeLockFile(root, lockFile{Skills: map[string]Record{}}); err != nil {
		return err
	}
	slog.Warn("preserved damaged skill installation records; existing skills have unknown origin", "backup", filepath.Base(backup.Name()))
	return nil
}

func Read(skillsRoot string) (map[string]Record, error) {
	var records map[string]Record
	err := readSnapshot(skillsRoot, false, func(snapshot map[string]Record) error {
		records = snapshot
		return nil
	})
	return records, err
}

// Lookup reads the atomically published origin without creating a lock file
// for older installations that have never recorded provenance.
func Lookup(root, name string) (Record, error) {
	f, err := filebrowse.OpenFile(root, lockFileName)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return Record{}, err
	}
	var records lockFile
	if err := json.Unmarshal(jsonfile.TrimUTF8BOM(data), &records); err != nil {
		return Record{}, err
	}
	return records.Skills[name], nil
}

// DisplayURL omits local paths, userinfo, signed queries and fragments.
func (r Record) DisplayURL() string {
	u, err := url.Parse(r.SourceURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

// ReadSnapshot holds the installation lock while consuming origins and files.
// It creates a missing root so concurrent installations share the same lock.
// The callback must not call other installstate functions.
func ReadSnapshot(skillsRoot string, consume func(map[string]Record) error) error {
	return readSnapshot(skillsRoot, true, consume)
}

func readSnapshot(skillsRoot string, createRoot bool, consume func(map[string]Record) error) error {
	installRecordsMu.Lock()
	defer installRecordsMu.Unlock()
	lock, err := acquireRecordsLock(skillsRoot, createRoot)
	if err != nil {
		return err
	}
	if lock == nil {
		return consume(map[string]Record{})
	}
	defer lock.Close()
	payload, err := readLockFile(skillsRoot)
	if err != nil {
		return err
	}
	return consume(payload.Skills)
}

// RestoreRecords merges preserved origins with regenerated origins without modifying the recovery inputs.
func RestoreRecords(preservedRoot, generatedRoot, targetRoot string) error {
	installRecordsMu.Lock()
	defer installRecordsMu.Unlock()
	// Unreadable origins do not prevent skill recovery; original files remain available for rollback.
	preserved, _ := readLockFile(preservedRoot)
	generated, _ := readLockFile(generatedRoot)
	if preserved.Skills == nil {
		preserved.Skills = make(map[string]Record)
	}
	for name, record := range generated.Skills {
		if _, exists := preserved.Skills[name]; !exists || record.SourceKind() == SourceBuiltin {
			preserved.Skills[name] = record
		}
	}
	return writeLockFile(targetRoot, preserved)
}

// Update also coordinates a local install or removal. Persist first
// so a lock-file write failure leaves skill files untouched; restore the previous
// record if the file operation fails. A nil record removes the installation entry.
func Update(skillsRoot, name string, record *Record, apply func() error) error {
	return UpdateMany(skillsRoot, map[string]*Record{strings.TrimSpace(name): record}, apply)
}

// UpdateIf checks the destination under the installation lock. A false result
// leaves both the files and installation records untouched.
func UpdateIf(root, name string, record *Record, shouldUpdate func() (bool, error), apply func() error) error {
	skipped := errors.New("skip installation")
	err := updateChecked(root, map[string]*Record{name: record}, nil, func(map[string]Record) error {
		update, err := shouldUpdate()
		if err == nil && !update {
			return skipped
		}
		return err
	}, apply)
	if err == skipped {
		return nil
	}
	return err
}

// UpdateMany persists related installation records together and restores them
// when the prepared file operation fails.
func UpdateMany(skillsRoot string, records map[string]*Record, apply func() error) error {
	return updateChecked(skillsRoot, records, nil, nil, apply)
}

// UpdateChecked rejects a confirmation if either the files or their origin changed.
// The comparison and installation share the same process and filesystem lock.
func UpdateChecked(root, name string, record *Record, expected string, apply func() error) error {
	return updateChecked(root, map[string]*Record{name: record}, map[string]string{name: expected}, nil, apply)
}

func updateChecked(skillsRoot string, records map[string]*Record, expected map[string]string, check func(map[string]Record) error, apply func() error) error {
	installRecordsMu.Lock()
	defer installRecordsMu.Unlock()
	lock, err := acquireRecordsLock(skillsRoot, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	payload, err := readLockFile(skillsRoot)
	if err != nil {
		return err
	}
	for name, token := range expected {
		actual, err := snapshotToken(skillsRoot, name, payload.Skills[name])
		if err != nil {
			return err
		}
		if token == "" || actual != token {
			return ErrInstallationChanged
		}
	}
	if check != nil {
		if err := check(payload.Skills); err != nil {
			return err
		}
	}
	rollback, finish, err := cancelActivations(skillsRoot, records)
	if err != nil {
		return err
	}
	if err := updateManyLocked(skillsRoot, payload, records, apply); err != nil {
		return errors.Join(err, rollback())
	}
	if err := finish(); err != nil {
		// Cancellation is already durable. Retry artifact cleanup on the next sync.
		slog.Warn("cleanup cancelled skill activation", "error", err)
	}
	return nil
}

// Reconcile computes file and origin changes while holding the installation lock.
// Files are activated before origin records are committed. Callers must provide
// crash recovery for file changes; the callback must not call installstate functions.
func Reconcile(root string, prepare func(map[string]Record) (map[string]*Record, func() error, error)) error {
	installRecordsMu.Lock()
	defer installRecordsMu.Unlock()
	lock, err := acquireRecordsLock(root, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	payload, err := readLockFile(root)
	if err != nil {
		return err
	}
	records, apply, err := prepare(maps.Clone(payload.Skills))
	if err != nil {
		return err
	}
	// Reconcile callers must journal file changes so an interrupted record commit
	// can be recovered. Never advertise a new version before activating its files.
	if apply != nil {
		if err := apply(); err != nil {
			return err
		}
	}
	return updateManyLocked(root, payload, records, nil)
}

func updateManyLocked(skillsRoot string, payload lockFile, records map[string]*Record, apply func() error) error {
	previous := maps.Clone(payload.Skills)
	changed := false
	for name, record := range records {
		old, existed := payload.Skills[name]
		if record != nil {
			next := *record
			next.Slug = name
			next.UpdatedAt = time.Now().UTC()
			next.InstalledAt = next.UpdatedAt
			if existed && !old.InstalledAt.IsZero() {
				next.InstalledAt = old.InstalledAt
			}
			payload.Skills[name] = next
		} else {
			delete(payload.Skills, name)
		}
		changed = changed || record != nil || existed
	}
	if changed {
		if err := writeLockFile(skillsRoot, payload); err != nil {
			return err
		}
	}
	if apply != nil {
		if err := apply(); err != nil {
			payload.Skills = previous
			if changed {
				return errors.Join(err, writeLockFile(skillsRoot, payload))
			}
			return err
		}
	}
	return nil
}

func writeLockFile(skillsRoot string, payload lockFile) error {
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("encode skill lock file: %w", err)
	}
	path := lockFilePath(skillsRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create skills root: %w", err)
	}
	return writeFileAtomic(path, append(data, '\n'), 0o644)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".skill-lock-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary skill lock file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temporary skill lock file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary skill lock file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary skill lock file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary skill lock file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace skill lock file: %w", err)
	}
	cleanup = false
	return nil
}

func lockFilePath(skillsRoot string) string {
	return filepath.Join(skillsRoot, lockFileName)
}
