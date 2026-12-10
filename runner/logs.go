package runner

import (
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
type logShipper struct {
	client  logClient
	taskID  string
	leaseID string
	log     *slog.Logger

	mu        sync.Mutex
	pending   []*bloomeryv1.LogChunk
	size      int
	seq       int64
	truncated bool
	kick      chan struct{}
	done      chan struct{}
}

type logClient interface {
	StreamLogs(context.Context, *connect.Request[bloomeryv1.StreamLogsRequest]) (*connect.Response[bloomeryv1.StreamLogsResponse], error)
}

func newLogShipper(ctx context.Context, c logClient, taskID, leaseID string, log *slog.Logger) *logShipper {
	s := &logShipper{client: c, taskID: taskID, leaseID: leaseID, log: log, kick: make(chan struct{}, 1), done: make(chan struct{})}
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
	for len(p) > 0 {
		n := min(len(p), logChunkBytes)
		s.seq++
		s.pending = append(s.pending, &bloomeryv1.LogChunk{Seq: s.seq, Stream: stream, Data: append([]byte(nil), p[:n]...)})
		s.size += n
		p = p[n:]
	}
	if s.size >= logBatchBytes {
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
}

func (s *logShipper) loop(ctx context.Context) {
	defer close(s.done)
	t := time.NewTicker(logFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flush(context.WithoutCancel(ctx))
			return
		case <-t.C:
		case <-s.kick:
		}
		s.flush(ctx)
	}
}

func (s *logShipper) flush(ctx context.Context) {
	s.mu.Lock()
	batch := s.pending
	s.pending, s.size = nil, 0
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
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

// close sends what is left; call after ctx passed to newLogShipper ends.
func (s *logShipper) wait() { <-s.done }
