package driveworkspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const UploadPartSize int64 = 8 << 20

var (
	ErrUploadExpired = errors.New("drive_upload_expired")
	ErrUploadChanged = errors.New("drive_upload_changed")
)

// Use a bounded lock table to serialize retries, cancellation and completion
// for each upload. Only a confirmed S3 part advances the durable offset.
var uploadLocks [256]sync.Mutex
var uploadHTTP = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: driveHTTPClient.CheckRedirect}

type MultipartTarget interface {
	UploadTarget
	EnsureDirectory(context.Context, string) error
}

type UploadSpec struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Conflict string `json:"conflict,omitempty"`
}

type UploadProgress struct {
	Path    string   `json:"path"`
	Offset  int64    `json:"offset"`
	Digests []string `json:"digests,omitempty"`
	Done    bool     `json:"done"`
}

type uploadRecord struct {
	Spec     UploadSpec
	Target   string
	UploadID string
	Previous string
	Parts    []uploadedPart
	Done     bool
}

type uploadedPart struct{ ETag, Digest string }

func (u *uploadRecord) offset() int64 {
	return min(int64(len(u.Parts))*UploadPartSize, u.Spec.Size)
}

type MultipartRequest struct {
	ID, Action string
	Spec       UploadSpec
	Number     int
	Body       io.Reader
}

type multipartStore struct {
	client      *s3.Client
	bucket, dir string
}

// Keep S3 upload identifiers and ETags on the server. The browser retains
// only a random request ID and the source file metadata for each transfer.
func (s Session) UploadMultipart(ctx context.Context, driveID string, files MultipartTarget, req MultipartRequest) (UploadProgress, error) {
	if driveID != s.DriveID() {
		return UploadProgress{}, ErrAccountChanged
	}
	a, err := loadDriveAccount(ctx, s)
	if err != nil {
		return UploadProgress{}, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return UploadProgress{}, ErrFileTransfer
	}
	dir := filepath.Join(cache, "csgclaw", "drive-uploads", identityHash(a.owner, a.S3Endpoint, a.Bucket, a.Region))
	store := multipartStore{a.s3Client(uploadHTTP), a.Bucket, dir}
	return store.run(ctx, files, req)
}

func (m multipartStore) run(ctx context.Context, files MultipartTarget, req MultipartRequest) (UploadProgress, error) {
	var result UploadProgress
	key, err := hex.DecodeString(req.ID)
	if err != nil || len(key) != 16 || strings.ToLower(req.ID) != req.ID {
		return result, ErrFilePath
	}
	lock := &uploadLocks[key[0]]
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	name := filepath.Join(m.dir, req.ID+".json")
	data, err := os.ReadFile(name)
	var u uploadRecord
	switch {
	case errors.Is(err, os.ErrNotExist):
		if req.Action == "cancel" {
			return result, nil
		}
		if req.Action != "start" {
			return result, ErrUploadExpired
		}
		if err := m.start(ctx, files, req.ID, req.Spec, &u); err != nil {
			return result, err
		}
		if err := saveRecord(name, &u); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = m.abort(cleanup, &u)
			return result, ErrFileTransfer
		}
	case err != nil || json.Unmarshal(data, &u) != nil || !ValidFilePath(u.Target) || u.UploadID == "":
		return result, ErrFileTransfer
	}
	switch req.Action {
	case "start":
		if req.Spec != u.Spec {
			return result, ErrUploadChanged
		}
		result.Digests = make([]string, len(u.Parts))
		for i, p := range u.Parts {
			result.Digests[i] = p.Digest
		}
	case "part":
		if u.Done {
			return result, ErrUploadChanged
		}
		if err := m.part(ctx, &u, req.Number, req.Body); err != nil {
			return result, err
		}
		if err := saveRecord(name, &u); err != nil {
			return result, ErrFileTransfer
		}
	case "complete":
		if !u.Done {
			if err := m.complete(ctx, files, req.ID, &u); err != nil {
				return result, err
			}
			u.Done = true
			if err := saveRecord(name, &u); err != nil {
				return result, ErrFileTransfer
			}
		}
	case "cancel":
		if !u.Done {
			if err := m.abort(ctx, &u); err != nil {
				return result, err
			}
		}
		if err := os.Remove(name); err != nil {
			return result, ErrFileTransfer
		}
		return result, nil
	default:
		return result, ErrFilePath
	}
	result.Path = u.Target
	result.Offset = u.offset()
	result.Done = u.Done
	return result, nil
}

func saveRecord(name string, record *uploadRecord) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(record)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

func uploadStatus(err error) int {
	var response interface{ HTTPStatusCode() int }
	if errors.As(err, &response) {
		return response.HTTPStatusCode()
	}
	return 0
}

func (m multipartStore) head(ctx context.Context, target string) (*s3.HeadObjectOutput, error) {
	obj, err := m.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &m.bucket, Key: &target})
	if uploadStatus(err) == 404 {
		return nil, nil
	}
	if err != nil {
		return nil, ErrFileTransfer
	}
	return obj, nil
}

func (m multipartStore) start(ctx context.Context, files MultipartTarget, id string, s UploadSpec, u *uploadRecord) error {
	if !ValidFilePath(s.Path) || !strings.Contains(s.Path, "/") || s.Size < UploadPartSize || s.Size > UploadPartSize*10000 ||
		(s.Conflict != "" && s.Conflict != "rename" && s.Conflict != "overwrite") {
		return ErrFilePath
	}
	project, _, _ := strings.Cut(s.Path, "/")
	root, err := files.stat(ctx, project)
	if err != nil {
		return err
	}
	if !root.IsDir {
		return ErrUploadParentFile
	}
	if err := files.EnsureDirectory(ctx, path.Dir(s.Path)); err != nil {
		return err
	}
	target := s.Path
	for index := 1; ; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Conflict == "rename" {
			ext := path.Ext(s.Path)
			if ext == path.Base(s.Path) {
				ext = ""
			}
			target = strings.TrimSuffix(s.Path, ext) + " (" + strconv.Itoa(index) + ")" + ext
		}
		entry, err := files.stat(ctx, target)
		if err == nil {
			if s.Conflict == "rename" {
				continue
			}
			if entry.IsDir {
				return ErrUploadFolderExists
			}
			if s.Conflict != "overwrite" {
				return ErrFileExists
			}
		} else if !errors.Is(err, ErrFileMissing) {
			return err
		}
		obj, err := m.head(ctx, target)
		if err != nil {
			return err
		}
		if obj != nil {
			if s.Conflict == "rename" {
				continue
			}
			if s.Conflict != "overwrite" {
				return ErrFileExists
			}
			u.Previous = aws.ToString(obj.ETag)
		}
		break
	}
	out, err := m.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &m.bucket, Key: &target,
		Metadata: map[string]string{"csgclaw-upload": id}})
	if err != nil || aws.ToString(out.UploadId) == "" {
		return ErrFileTransfer
	}
	u.Spec = s
	u.Target = target
	u.UploadID = *out.UploadId
	return nil
}

func (m multipartStore) part(ctx context.Context, u *uploadRecord, number int, body io.Reader) error {
	if number < 1 || number > len(u.Parts)+1 || body == nil {
		return ErrFilePath
	}
	length := min(UploadPartSize, u.Spec.Size-int64(number-1)*UploadPartSize)
	if length <= 0 {
		return ErrFilePath
	}
	data := make([]byte, length+1)
	n, err := io.ReadFull(body, data)
	if err != io.ErrUnexpectedEOF || int64(n) != length {
		return ErrFilePath
	}
	data = data[:n]
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	if number <= len(u.Parts) {
		if u.Parts[number-1].Digest != digest {
			return ErrUploadChanged
		}
		return nil
	}
	out, err := m.client.UploadPart(ctx, &s3.UploadPartInput{Bucket: &m.bucket, Key: &u.Target, UploadId: &u.UploadID,
		PartNumber: aws.Int32(int32(number)), Body: bytes.NewReader(data), ContentLength: &length})
	if uploadStatus(err) == 404 {
		return ErrUploadExpired
	}
	if err != nil || aws.ToString(out.ETag) == "" {
		return ErrFileTransfer
	}
	u.Parts = append(u.Parts, uploadedPart{*out.ETag, digest})
	return nil
}

func (m multipartStore) complete(ctx context.Context, files MultipartTarget, id string, u *uploadRecord) error {
	if u.offset() != u.Spec.Size {
		return ErrFilePath
	}
	// Reconcile a lost completion response before deciding whether the name is occupied.
	obj, err := m.head(ctx, u.Target)
	if err != nil {
		return err
	}
	if obj != nil && obj.Metadata["csgclaw-upload"] == id && aws.ToInt64(obj.ContentLength) == u.Spec.Size {
		return nil
	}
	if obj != nil && (u.Previous == "" || u.Previous != aws.ToString(obj.ETag)) {
		return ErrFileExists
	}
	// A paused transfer must not recreate a deleted destination.
	if parent, err := files.stat(ctx, path.Dir(u.Target)); err != nil {
		return err
	} else if !parent.IsDir {
		return ErrUploadParentFile
	}
	if info, err := files.stat(ctx, u.Target); err == nil {
		if info.IsDir {
			return ErrUploadFolderExists
		}
		if u.Spec.Conflict != "overwrite" {
			return ErrFileExists
		}
	} else if !errors.Is(err, ErrFileMissing) {
		return err
	}
	items := make([]types.CompletedPart, len(u.Parts))
	for i, p := range u.Parts {
		items[i] = types.CompletedPart{ETag: &p.ETag, PartNumber: aws.Int32(int32(i + 1))}
	}
	input := &s3.CompleteMultipartUploadInput{Bucket: &m.bucket, Key: &u.Target, UploadId: &u.UploadID, MultipartUpload: &types.CompletedMultipartUpload{Parts: items}}
	if u.Previous != "" {
		input.IfMatch = &u.Previous
	} else {
		input.IfNoneMatch = aws.String("*")
	}
	_, err = m.client.CompleteMultipartUpload(ctx, input)
	switch uploadStatus(err) {
	case 409, 412:
		return ErrFileExists
	case 404:
		return ErrUploadExpired
	}
	if err != nil {
		return ErrFileTransfer
	}
	return nil
}

func (m multipartStore) abort(ctx context.Context, u *uploadRecord) error {
	_, err := m.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: &m.bucket, Key: &u.Target, UploadId: &u.UploadID})
	if err != nil && uploadStatus(err) != 404 {
		return ErrFileTransfer
	}
	return nil
}
