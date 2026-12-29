package application

// Snapshot includes excluded files and directories so membership and path
// replacements are visible even when the edited bytes have not changed.
type Snapshot map[string]Entry

type Entry struct {
	Dev, Ino uint64
	Mode     uint32
	Data     []byte
	Hash     [32]byte
}
