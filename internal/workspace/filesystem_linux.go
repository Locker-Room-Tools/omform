package workspace

import (
	"os"

	"golang.org/x/sys/unix"
)

func supportedFilesystem(dir *os.File) bool {
	var stat unix.Statfs_t
	return unix.Fstatfs(int(dir.Fd()), &stat) == nil && stat.Flags&unix.ST_RDONLY == 0 &&
		(stat.Type == unix.EXT4_SUPER_MAGIC || stat.Type == unix.XFS_SUPER_MAGIC)
}

func birthTime(file *os.File) (int64, int64, error) {
	var st unix.Statx_t
	if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BTIME, &st); err != nil {
		return 0, 0, err
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return 0, 0, ErrUnauthorized
	}
	return st.Btime.Sec, int64(st.Btime.Nsec), nil
}
