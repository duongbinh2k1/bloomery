package runner

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

const (
	logFlushEvery = 500 * time.Millisecond
	logBatchBytes = 64 << 10
	logChunkBytes = 16 << 10
)

// logShipper batches task output and sends it with StreamLogs. Logs are
// best effort: a failed send is logged and dropped, never fails the task.
//
// Output is cut at line ends and every batch passes through redact before
// it leaves the runner (ADR 0033). A line without its end yet is held for
// up to two flushes, so a secret written in one go is never split across
// batches.
type logShipper struct {
	client  logClient
	taskID  string
	leaseID string
	log     *slog.Logger
	redact  redactor // nil sends output as is (tests only)

	mu        sync.Mutex
	pending   []*bloomeryv1.LogChunk
	partial   map[string][]byte // per stream, output after the last line end
	stale     map[string]bool   // partial survived one flush already
	size      int
	seq       int64
	truncated bool
	kick      chan struct{}
	done      chan struct{}
}

type logClient interface {
	StreamLogs(context.Context, *connect.Request[bloomeryv1.StreamLogsRequest]) (*connect.Response[bloomeryv1.StreamLogsResponse], error)
}

func newLogShipper(ctx context.Context, c logClient, taskID, leaseID string, log *slog.Logger, redact redactor) *logShipper {
	s := &logShipper{client: c, taskID: taskID, leaseID: leaseID, log: log, redact: redact,
		partial: map[string][]byte{}, stale: map[string]bool{}, kick: make(chan struct{}, 1), done: make(chan struct{})}
	go s.loop(ctx)
	return s
}

// stream returns an io.Writer for one stream (stdout, stderr, system).
func (s *logShipper) stream(name string) streamWriter { return streamWriter{s: s, name: name} }

type streamWriter struct {
	s    *logShipper
	name string
}

func (w streamWriter) Write(p []byte) (int, error) {
	w.s.add(w.name, p)
	return len(p), nil
}

func (s *logShipper) add(stream string, p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.truncated {
		return
	}
	buf := append(s.partial[stream], p...)
	cut := bytes.LastIndexByte(buf, '\n') + 1
	if len(buf)-cut > logChunkBytes {
		cut = len(buf) // a very long line goes out in pieces
	}
	s.queue(stream, buf[:cut])
	s.partial[stream] = append([]byte(nil), buf[cut:]...)
	if cut > 0 {
		s.stale[stream] = false
	}
	if s.size >= logBatchBytes {
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
}

// queue appends whole lines to the pending chunks, filling the last chunk
// of the same stream first. Callers hold s.mu.
func (s *logShipper) queue(stream string, p []byte) {
	s.size += len(p)
	for len(p) > 0 {
		if n := len(s.pending); n > 0 {
			last := s.pending[n-1]
			if room := logChunkBytes - len(last.Data); last.GetStream() == stream && room > 0 {
				k := min(len(p), room)
				last.Data = append(last.Data, p[:k]...)
				p = p[k:]
				continue
			}
		}
		k := min(len(p), logChunkBytes)
		s.seq++
		s.pending = append(s.pending, &bloomeryv1.LogChunk{Seq: s.seq, Stream: stream, Data: append([]byte(nil), p[:k]...)})
		p = p[k:]
	}
}

// takePartial queues held partial lines: those already held through one
// flush, or all of them when final.
func (s *logShipper) takePartial(final bool) {
	for stream, p := range s.partial {
		if len(p) == 0 {
			continue
		}
		if !final && !s.stale[stream] {
			s.stale[stream] = true
			continue
		}
		s.queue(stream, p)
		s.partial[stream], s.stale[stream] = nil, false
	}
}

func (s *logShipper) loop(ctx context.Context) {
	defer close(s.done)
	t := time.NewTicker(logFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flush(context.WithoutCancel(ctx), true)
			return
		case <-t.C:
		case <-s.kick:
		}
		s.flush(ctx, false)
	}
}

func (s *logShipper) flush(ctx context.Context, final bool) {
	s.mu.Lock()
	s.takePartial(final)
	batch := s.pending
	s.pending, s.size = nil, 0
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s.redactBatch(ctx, batch)
	resp, err := s.client.StreamLogs(ctx, connect.NewRequest(&bloomeryv1.StreamLogsRequest{TaskId: s.taskID, LeaseId: s.leaseID, Chunks: batch}))
	if err != nil {
		s.log.WarnContext(ctx, "send task logs", "task_id", s.taskID, "error", err)
		return
	}
	if resp.Msg.GetTruncated() {
		s.mu.Lock()
		s.truncated = true
		s.mu.Unlock()
	}
}

// redactBatch cuts secrets out of the chunks in place; they are not shared
// once taken from pending.
func (s *logShipper) redactBatch(ctx context.Context, batch []*bloomeryv1.LogChunk) {
	if s.redact == nil {
		return
	}
	texts := make([]string, len(batch))
	for i, c := range batch {
		texts[i] = string(c.GetData())
	}
	out, err := redactTexts(ctx, s.redact, texts)
	if err != nil {
		s.log.WarnContext(ctx, "redact task logs; batch withheld", "task_id", s.taskID, "error", err)
		for i := range out {
			out[i] += "\n"
		}
	}
	for i, c := range batch {
		if out[i] != texts[i] {
			c.Data = []byte(out[i])
		}
	}
}

// close sends what is left; call after ctx passed to newLogShipper ends.
func (s *logShipper) wait() { <-s.done }
