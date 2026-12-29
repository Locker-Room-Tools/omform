package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"

	"golang.org/x/sys/unix"
)

const payloadName = "pending"
const progressPrefix = "progress-v1\n"

type progress struct {
	Payload   [32]byte
	Completed int
	Intent    bool
	Recovery  *recovery
}

// Called only after history excluded a pending transaction. A crash before
// publishing progress may leave an unreferenced payload in this private slot.
func preparePayload(state *os.File, j journal) error {
	fd := int(state.Fd())
	if err := unix.Unlinkat(fd, payloadName, 0); err != nil && err != unix.ENOENT {
		return err
	}
	op := *j.Pending
	op.Recovery = nil
	base := j
	base.Pending = &op
	data, err := json.Marshal(base)
	if err != nil {
		return err
	}
	if _, err = storeFile(state, payloadName, data, 0600); err != nil {
		return err
	}
	if err = state.Sync(); err != nil {
		return err
	}
	j.Pending.payload = sha256.Sum256(data)
	return nil
}

func (op *operation) progressBytes() ([]byte, error) {
	data, err := json.Marshal(progress{op.payload, op.Completed, op.Intent, op.Recovery})
	return append([]byte(progressPrefix), data...), err
}

func readPayload(dir *os.File, digest [32]byte) ([]byte, error) {
	data, err := readPrivate(dir, payloadName)
	if err != nil || sha256.Sum256(data) != digest {
		return nil, errRecovery
	}
	return data, nil
}

func resumeProgress(dir *os.File, data []byte) (journal, error) {
	var p progress
	var j journal
	if json.Unmarshal(data[len(progressPrefix):], &p) != nil {
		return j, errRecovery
	}
	base, err := readPayload(dir, p.Payload)
	if err != nil || !decodeJournal(base, &j) || j.Pending == nil || j.Pending.Completed != 0 || j.Pending.Intent || j.Pending.Recovery != nil {
		return journal{}, errRecovery
	}
	op := j.Pending
	op.payload, op.Completed, op.Intent, op.Recovery = p.Payload, p.Completed, p.Intent, p.Recovery
	canonical, err := op.progressBytes()
	if err != nil || !bytes.Equal(canonical, data) {
		return journal{}, errRecovery
	}
	return j, nil
}
