//go:build !linux

package computeruse

func NewManagedDriver(driver *CuaDriver, _, _ string) Driver { return driver }
