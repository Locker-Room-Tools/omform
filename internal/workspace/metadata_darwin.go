//go:build darwin && arm64 && cgo

package workspace

/*
#include <sys/acl.h>
#include <errno.h>

static int noACL(int fd) {
	acl_t acl = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
	if (!acl) return errno == ENOENT;
	acl_entry_t entry;
	int empty = acl_get_entry(acl, ACL_FIRST_ENTRY, &entry) == -1 && errno == EINVAL;
	acl_free(acl);
	return empty;
}
*/
import "C"

import (
	"bytes"

	"golang.org/x/sys/unix"
)

const worktreeWrites = true

func noACL(fd int) bool { return C.noACL(C.int(fd)) != 0 }

// Replacing an inode would discard ACLs and user metadata. macOS assigns
// provenance itself to newly created files.
func plainFile(fd int, st unix.Stat_t) bool {
	if st.Flags != 0 || !noACL(fd) {
		return false
	}
	var attrs [256]byte
	n, err := unix.Flistxattr(fd, attrs[:])
	return err == nil && (n == 0 || bytes.Equal(attrs[:n], []byte("com.apple.provenance\x00")))
}
