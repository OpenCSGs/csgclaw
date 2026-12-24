//go:build !darwin

package driveworkspace

// FUSE and WinFsp report unmounts through rclone.
func hostMountGuard(string) (func() error, error) { return nil, nil }
