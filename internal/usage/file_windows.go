package usage

import "os"

const nonblock = 0

// The user cache directory is under %LocalAppData%, which other users cannot
// write to.
func checkOwner(string, os.FileInfo) error {
	return nil
}
