package driveworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

var controlClient = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *mount) call(ctx context.Context, method string, input map[string]any, out any) error {
	if input == nil {
		input = map[string]any{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.address+"/"+method, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.SetBasicAuth("csgclaw", p.password)
	req.Header.Set("Content-Type", "application/json")
	res, err := controlClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("rclone %s returned HTTP %d", method, res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
	}
	return nil
}
func (p *mount) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

var errDetached = errors.New("Drive workspace was unmounted")

func (p *mount) ready(ctx context.Context) error {
	var result struct{ MountPoints []struct{ MountPoint string } }
	if err := p.call(ctx, "mount/listmounts", nil, &result); err != nil {
		return err
	}
	for _, v := range result.MountPoints {
		if samePath(v.MountPoint, p.Point) {
			return nil
		}
	}
	return errDetached
}
func (p *mount) stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	// An externally detached filesystem is already absent from mount/listmounts.
	var mounts struct{ MountPoints []struct{ MountPoint string } }
	if err := p.call(ctx, "mount/listmounts", nil, &mounts); err != nil {
		return err
	}
	if len(mounts.MountPoints) > 0 {
		for {
			var result struct {
				DiskCache *struct {
					ErroredFiles, UploadsQueued, UploadsInProgress int
					OutOfSpace                                     bool
				}
			}
			if err := p.call(ctx, "vfs/stats", nil, &result); err != nil {
				return err
			}
			d := result.DiskCache
			if d == nil || d.OutOfSpace || d.ErroredFiles != 0 {
				return errors.New("rclone could not save workspace writes")
			}
			if d.UploadsQueued == 0 && d.UploadsInProgress == 0 {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		hadRoot := p.root != nil
		p.closeRoot()
		if err := p.call(ctx, "mount/unmount", map[string]any{"mountPoint": p.Point}, nil); err != nil {
			if hadRoot && p.ready(ctx) == nil {
				p.root, _ = os.OpenRoot(p.Point)
			}
			return err
		}
	}
	p.closeRoot()
	if err := p.call(ctx, "core/quit", nil, nil); err != nil && !p.exited() {
		return err
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
