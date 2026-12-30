//go:build !windows

package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The subprocess owns an outbound connection, as the desktop browser proxy
// does. Its signal handler is the real csgclaw entrypoint handler.
func TestDesktopPortCleanupSignal(t *testing.T) {
	if mode := os.Getenv("CSGCLAW_TEST_SIGNAL_MODE"); mode != "" {
		err := executeWithSignalContext([]string{mode}, func(ctx context.Context, _ []string) error {
			resp, err := http.Get(os.Getenv("CSGCLAW_TEST_SIGNAL_URL"))
			if err != nil {
				return err
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			fmt.Println("ready")
			input := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(os.Stdin)
				if scanner.Scan() {
					input <- scanner.Text()
				}
			}()
			select {
			case <-ctx.Done():
				fmt.Println("canceled")
			case <-input:
				fmt.Println("alive")
			}
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	_, lsofErr := exec.LookPath("lsof")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	for _, tc := range []struct {
		name   string
		mode   string
		signal os.Signal
		want   string
	}{
		{"desktop SIGTERM", "_desktop-serve", syscall.SIGTERM, "alive"},
		{"desktop SIGINT", "_desktop-serve", os.Interrupt, "canceled"},
		{"ordinary serve SIGTERM", "serve", syscall.SIGTERM, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDesktopPortCleanupSignal$")
			cmd.Env = append(os.Environ(), "CSGCLAW_TEST_SIGNAL_MODE="+tc.mode, "CSGCLAW_TEST_SIGNAL_URL=http://"+listener.Addr().String())
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			})
			output := bufio.NewScanner(stdout)
			if !output.Scan() || output.Text() != "ready" {
				t.Fatalf("child readiness = %q", output.Text())
			}

			if lsofErr == nil {
				port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
				pids, err := exec.Command("lsof", "-nP", "-tiTCP:"+port).Output()
				if err != nil {
					t.Fatalf("lsof: %v", err)
				}
				found := false
				for _, pid := range strings.Fields(string(pids)) {
					found = found || pid == fmt.Sprint(cmd.Process.Pid)
				}
				if !found {
					t.Fatalf("outbound client PID %d absent from lsof output %q", cmd.Process.Pid, pids)
				}
			} else {
				t.Log("lsof is unavailable; verifying signal handling without port lookup")
			}

			// Signal only the child created by this test, never the lsof results.
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			if tc.want == "alive" {
				log := bufio.NewScanner(stderr)
				if !log.Scan() || !strings.Contains(log.Text(), "ignoring SIGTERM") {
					t.Fatalf("signal diagnostic = %q", log.Text())
				}
				if _, err := io.WriteString(stdin, "check\n"); err != nil {
					t.Fatal(err)
				}
			}
			if !output.Scan() || output.Text() != tc.want {
				t.Fatalf("after signal = %q, want %q", output.Text(), tc.want)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
