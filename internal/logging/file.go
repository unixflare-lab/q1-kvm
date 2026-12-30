package logging

import (
	"os"
	"sync"
)

// boundedFile keeps the newest log lines: when path is full it becomes path.1.
type boundedFile struct {
	mu   sync.Mutex
	path string
	max  int64
	size int64
	file *os.File
}

func (b *boundedFile) write(p []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.file != nil && b.size+int64(len(p)) > b.max {
		_ = b.file.Close()
		b.file = nil
		if err := os.Rename(b.path, b.path+".1"); err != nil {
			return err
		}
	}
	if b.file == nil {
		f, err := os.OpenFile(b.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		b.file, b.size = f, 0
		if info, err := f.Stat(); err == nil {
			b.size = info.Size()
		}
	}
	n, err := b.file.Write(p)
	b.size += int64(n)
	return err
}

// KeepFile also writes the log to path, which takes at most twice max bytes.
// It suits a RAM file system on devices that store no log.
func KeepFile(path string, max int64) {
	keptFile.Store(&boundedFile{path: path, max: max})
}
