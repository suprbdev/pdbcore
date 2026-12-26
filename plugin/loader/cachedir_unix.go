//go:build unix

package loader

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// checkCacheDir refuses a cache directory that another user can write to,
// itself or anything in it: the code in it runs in this process. One that does
// not exist is created with access for this user only. Other servers may be
// writing to it, so a file that disappears during the check is left out.
func checkCacheDir(dir string) error {
	dir, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		var st fs.FileInfo
		if err == nil {
			st, err = os.Lstat(path)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link", path)
		}
		if st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be written by other users (mode %04o)", path, st.Mode().Perm())
		}
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() && sys.Uid != 0 {
			return fmt.Errorf("%s belongs to another user (uid %d)", path, sys.Uid)
		}
		return nil
	})
}
