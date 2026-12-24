package driveworkspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/processgroup"
)

var controlClient = &http.Client{Transport: &http.Transport{Proxy: nil, DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type rcloneControl struct {
	address, password string
	done              chan struct{}
	pid               int
	stopProcess       func()
}

func startRcloneControl(ctx context.Context, cmd *exec.Cmd, a account) (*rcloneControl, error) {
	stopCredentials, err := a.configureRclone(cmd)
	if err != nil {
		return nil, err
	}
	p := &rcloneControl{password: rand.Text(), done: make(chan struct{})}
	cmd.Env = append(cmd.Env, "RCLONE_RC_USER=csgclaw", "RCLONE_RC_PASS="+p.password)
	// Discover the port actually bound by the child. Never forward its diagnostics or credentials.
	read, write, err := os.Pipe()
	if err != nil {
		stopCredentials()
		return nil, err
	}
	cmd.Stderr = write
	stopProcess, err := startControlProcess(cmd)
	if err != nil {
		stopCredentials()
		read.Close()
		write.Close()
		return nil, err
	}
	p.pid = cmd.Process.Pid
	p.stopProcess = sync.OnceFunc(stopProcess)
	write.Close()
	address := make(chan string, 1)
	go func() {
		defer read.Close()
		scanner := bufio.NewScanner(read)
		for scanner.Scan() {
			_, raw, ok := strings.Cut(scanner.Text(), "Serving remote control on ")
			if !ok {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(raw))
			if err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" {
				select {
				case address <- "http://" + u.Host:
				default:
				}
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		p.stopProcess()
		stopCredentials()
		close(p.done)
	}()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		p.terminate()
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("rclone control service failed to start")
	case p.address = <-address:
	}
	return p, nil
}

func (p *rcloneControl) terminate() {
	p.stopProcess()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		if err := processgroup.Stop(p.pid, true); err == nil {
			<-p.done
		}
	}
}

func (p *mount) call(ctx context.Context, method string, input map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := p.post(ctx, method, input)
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

func (p *rcloneControl) post(ctx context.Context, method string, input map[string]any) (*http.Response, error) {
	if input == nil {
		input = map[string]any{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return p.request(ctx, http.MethodPost, method, bytes.NewReader(data), "")
}

func (p *rcloneControl) request(ctx context.Context, verb, path string, body io.Reader, byteRange string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, verb, p.address+(&url.URL{Path: "/" + path}).EscapedPath(), body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("csgclaw", p.password)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return controlClient.Do(req)
}

func (p *rcloneControl) exited() bool {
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
			return p.hostReady()
		}
	}
	return errDetached
}

func (p *mount) hostReady() error {
	if p.verifyHost == nil {
		return nil
	}
	return p.verifyHost()
}

func (p *mount) stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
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
		// A different volume can now occupy the same path. Drain writes above
		// even when the original volume is no longer attached.
		if err := p.hostReady(); err == nil {
			hadRoot := p.root != nil
			p.closeRoot()
			if err := p.call(ctx, "mount/unmount", map[string]any{"mountPoint": p.Point}, nil); err != nil {
				if hadRoot && p.ready(ctx) == nil {
					p.root, _ = os.OpenRoot(p.Point)
				}
				return err
			}
		} else if !errors.Is(err, errDetached) {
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
