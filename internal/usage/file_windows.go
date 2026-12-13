package usage

import (
	"fmt"
	"os"
)

// openNoFollow refuses a name that is a symlink or other reparse point before
// and after opening it, as Windows has no O_NOFOLLOW.
func openNoFollow(name string, flag int, perm os.FileMode) (*os.File, error) {
	notRegular := fmt.Errorf("%s is not a regular file", name)
	if fi, err := os.Lstat(name); err == nil && !fi.Mode().IsRegular() {
		return nil, notRegular
	}
	f, err := os.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	lfi, lerr := os.Lstat(name)
	ffi, ferr := f.Stat()
	if lerr != nil || ferr != nil || !lfi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
		f.Close()
		return nil, notRegular
	}
	return f, nil
}

// The user cache directory is under %LocalAppData%, which other users cannot
// write to.
func checkOwner(string, os.FileInfo) error {
	return nil
}
