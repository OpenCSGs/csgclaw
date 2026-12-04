package driveworkspace

// WinFsp directory mounts always require a nonexistent target.
func alreadyMounted(string) (bool, error) { return false, nil }
