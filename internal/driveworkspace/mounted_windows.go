package driveworkspace

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

var errWinFspPointExists = errors.New("WinFsp requires a new directory under an existing parent")

func prepareExistingPoint(point string, info os.FileInfo) error {
	if info.Mode()&(os.ModeIrregular|os.ModeSymlink) == 0 {
		return errWinFspPointExists
	}
	session, err := CurrentSession()
	if err != nil {
		return err
	}
	drive, err := session.PersonalDrive()
	if err != nil {
		return err
	}
	if !samePath(point, drive.Point) {
		return errWinFspPointExists
	}
	path, err := windows.UTF16PtrFromString(point)
	if err != nil {
		return err
	}
	// Keep the junction open through deletion. Denying delete sharing also
	// excludes a live WinFsp mount, which holds it open for delete-on-close.
	h, err := windows.CreateFile(path, windows.DELETE|windows.FILE_READ_ATTRIBUTES, 0,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open Drive junction: %w", err)
	}
	defer windows.CloseHandle(h)
	volume, err := driveJunctionVolume(h, point)
	if err != nil {
		return err
	}

	// Probe the volume from the verified handle, even if a parent is renamed.
	device, err := windows.UTF16PtrFromString(`\\?\GLOBALROOT` + volume)
	if err != nil {
		return err
	}
	target, err := windows.CreateFile(device, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err == nil {
		windows.CloseHandle(target)
		return errWinFspPointExists
	}
	if err != windows.ERROR_PATH_NOT_FOUND && err != windows.ERROR_FILE_NOT_FOUND {
		return fmt.Errorf("check Drive volume: %w", err)
	}
	deleteFile := byte(1) // FILE_DISPOSITION_INFO.DeleteFile
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1); err != nil {
		return fmt.Errorf("remove stale Drive junction: %w", err)
	}
	return nil
}

func driveJunctionVolume(h windows.Handle, point string) (string, error) {
	// Reject redirected parents, even when the requested path matches the account.
	expected := `\\?\` + point
	final := make([]uint16, len(expected)+1)
	n, err := windows.GetFinalPathNameByHandle(h, &final[0], uint32(len(final)), 0)
	if err != nil {
		return "", fmt.Errorf("resolve Drive junction: %w", err)
	}
	if n >= uint32(len(final)) || !samePath(windows.UTF16ToString(final[:n]), expected) {
		return "", errWinFspPointExists
	}
	var data [windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE]byte
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &data[0], uint32(len(data)), &n, nil); err != nil {
		return "", fmt.Errorf("read Drive junction: %w", err)
	}
	volume := winFspVolume(data[:n])
	if volume == "" {
		return "", errWinFspPointExists
	}
	return volume, nil
}
