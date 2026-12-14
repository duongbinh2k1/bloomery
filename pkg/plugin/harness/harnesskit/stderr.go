package harnesskit

import (
	"io"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// maxStderrTail is how much of a CLI's stderr Stderr keeps.
const maxStderrTail = 16 << 10

// Stderr is a CLI's stderr: it passes what the CLI writes on to W (nil
// drops it) and keeps the last 16 KiB, where a CLI that prints its errors
// there says why it failed. Not safe for concurrent writes, as io.Writer
// for one process's stderr need not be.
type Stderr struct {
	W    io.Writer
	tail []byte
}

func (s *Stderr) Write(p []byte) (int, error) {
	s.tail = append(s.tail, p...)
	if extra := len(s.tail) - maxStderrTail; extra > 0 {
		s.tail = append(s.tail[:0], s.tail[extra:]...)
	}
	if s.W == nil {
		return len(p), nil
	}
	return s.W.Write(p)
}

// BudgetRefusal reports whether the kept stderr carries the model gateway's
// refusal of a spent key (harness.BudgetRefusal, ADR 0073).
func (s *Stderr) BudgetRefusal() bool {
	return harness.BudgetRefusal(string(s.tail))
}
