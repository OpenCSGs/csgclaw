package driveworkspace

import "golang.org/x/sys/unix"

// macOS can detach NFS without notifying rclone. Read the kernel's mount
// table without issuing filesystem requests to an unresponsive NFS server.
func hostMountID(point string) (unix.Fsid, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return unix.Fsid{}, err
	}
	for {
		mounts := make([]unix.Statfs_t, n+4)
		n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
		if err != nil {
			return unix.Fsid{}, err
		}
		for i := range n {
			if unix.ByteSliceToString(mounts[i].Mntonname[:]) == point {
				return mounts[i].Fsid, nil
			}
		}
		if n < len(mounts) {
			return unix.Fsid{}, errDetached
		}
	}
}

func hostMountGuard(point string) (func() error, error) {
	id, err := hostMountID(point)
	if err != nil {
		return nil, err
	}
	return func() error {
		current, err := hostMountID(point)
		if err == nil && current != id {
			return errDetached
		}
		return err
	}, nil
}
