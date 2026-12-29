package workspace

import (
	"os"

	"golang.org/x/sys/unix"
)

func supportedFilesystem(dir *os.File) bool {
	var stat unix.Statfs_t
	return unix.Fstatfs(int(dir.Fd()), &stat) == nil &&
		stat.Flags&(unix.MNT_LOCAL|unix.MNT_RDONLY) == unix.MNT_LOCAL &&
		unix.ByteSliceToString(stat.Fstypename[:]) == "apfs"
}

func birthTime(file *os.File) (int64, int64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return 0, 0, err
	}
	return st.Btim.Sec, st.Btim.Nsec, nil
}
