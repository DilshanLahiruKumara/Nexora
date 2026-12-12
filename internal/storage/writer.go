package storage

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	writeChunkSize         = 4 * 1024 * 1024  // 4 MiB aligned positional WriteAt chunks
	defaultCheckpointBytes = 16 * 1024 * 1024 // Sync + WAL commit every 16 MiB
	defaultCheckpointTime  = 1 * time.Second
	defaultWriterQueueCap  = 12
)

// BufferPool recycles fixed-capacity byte slices via a bounded free-list so
// active downloads retain recycled slabs across GC cycles and keep engine RAM bounded.
type BufferPool struct {
	size int
	free chan []byte
}

// NewBufferPool creates a bounded pool yielding buffers of size bytes.
func NewBufferPool(size int) *BufferPool {
	if size <= 0 {
		size = 1024 * 1024
	}
	maxRecycled := (48 * 1024 * 1024) / size
	if maxRecycled < 4 {
		maxRecycled = 4
	}
	if maxRecycled > 24 {
		maxRecycled = 24
	}
	return &BufferPool{
		size: size,
		free: make(chan []byte, maxRecycled),
	}
}

// Get returns a buffer sliced to its full capacity.
func (p *BufferPool) Get() []byte {
	select {
	case b := <-p.free:
		return b[:cap(b)]
	default:
		return make([]byte, p.size)
	}
}

// Put returns a buffer to the bounded free-list if its capacity matches.
func (p *BufferPool) Put(b []byte) {
	if cap(b) != p.size {
		return
	}
	full := b[:cap(b)]
	select {
	case p.free <- full:
	default:
	}
}

// BlockWrite represents one complete downloaded block ready for sequential
// disk write, Sync, CRC32C calculation, and SQLite WAL commit.
type BlockWrite struct {
	BlockIndex int64
	Offset     int64
	Data       []byte
	IfaceID    string
	Release    func()
	ack        chan error
}

type flushReq struct {
	done chan error
}

// WriteBlockAndWait waits for a durable checkpoint once the write is accepted.
func (w *CoalescingWriter) WriteBlockAndWait(ctx context.Context, req BlockWrite) error {
	req.ack = make(chan error, 1)
	if err := w.WriteBlock(ctx, req); err != nil {
		return err
	}
	return <-req.ack
}

// CoalescingWriter owns the open .nexora.part file and serializes all writes,
// Sync checkpoints, CRC32C checksums, and SQLite WAL commits through one
// dedicated goroutine with bounded backpressure.
type CoalescingWriter struct {
	downloadID string
	file       *os.File
	journal    *Journal

	writeCh chan BlockWrite
	flushCh chan flushReq
	doneCh  chan struct{}

	errMu    sync.Mutex
	fatalErr error

	hookMu          sync.RWMutex
	writeHook       func(offset int64, data []byte) error
	checkpointBytes atomic.Int64

	closeOnce sync.Once
	closed    atomic.Bool

	writtenBytes atomic.Int64
	flushedBytes atomic.Int64
}

// NewCoalescingWriter opens/starts a dedicated writer goroutine for partFile.
func NewCoalescingWriter(downloadID string, partFile *os.File, journal *Journal, queueCap int) *CoalescingWriter {
	if queueCap <= 0 {
		queueCap = defaultWriterQueueCap
	}
	w := &CoalescingWriter{
		downloadID: downloadID,
		file:       partFile,
		journal:    journal,
		writeCh:    make(chan BlockWrite, queueCap),
		flushCh:    make(chan flushReq),
		doneCh:     make(chan struct{}),
	}
	w.checkpointBytes.Store(defaultCheckpointBytes)
	go w.loop()
	return w
}

// SetCheckpointBytes overrides the pending byte threshold before Sync + WAL
// commit (useful for deterministic crash/disk-full testing).
func (w *CoalescingWriter) SetCheckpointBytes(n int64) {
	if n > 0 {
		w.checkpointBytes.Store(n)
	}
}

// SetWriteHook installs an optional pre-write hook (e.g. to simulate ENOSPC
// disk-full errors in tests) invoked before WriteAt.
func (w *CoalescingWriter) SetWriteHook(fn func(offset int64, data []byte) error) {
	w.hookMu.Lock()
	w.writeHook = fn
	w.hookMu.Unlock()
}

// WriteBlock enqueues a completed block for writing, blocking when the bounded
// queue is full (applying backpressure to workers).
func (w *CoalescingWriter) WriteBlock(ctx context.Context, req BlockWrite) error {
	if w.closed.Load() {
		if req.Release != nil {
			req.Release()
		}
		return fmt.Errorf("writer is closed")
	}
	if err := w.Err(); err != nil {
		if req.Release != nil {
			req.Release()
		}
		return err
	}

	select {
	case w.writeCh <- req:
		return nil
	case <-w.doneCh:
		if req.Release != nil {
			req.Release()
		}
		if err := w.Err(); err != nil {
			return err
		}
		return fmt.Errorf("writer stopped")
	case <-ctx.Done():
		if req.Release != nil {
			req.Release()
		}
		return ctx.Err()
	}
}

// Flush drains queued writes, flushes the part file to disk, and commits all
// pending blocks to SQLite WAL.
func (w *CoalescingWriter) Flush(ctx context.Context) error {
	if err := w.Err(); err != nil {
		return err
	}
	req := flushReq{done: make(chan error, 1)}
	select {
	case w.flushCh <- req:
	case <-w.doneCh:
		return w.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close drains pending writes, checkpoints Sync -> CRC32C -> WAL, and closes
// the underlying part file.
func (w *CoalescingWriter) Close() error {
	var closeErr error
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		close(w.writeCh)
		<-w.doneCh
		closeErr = w.Err()
		if w.file != nil {
			if err := w.file.Close(); err != nil && closeErr == nil {
				closeErr = err
			}
		}
	})
	return closeErr
}

// Err returns the first fatal I/O or journal error encountered, if any.
func (w *CoalescingWriter) Err() error {
	w.errMu.Lock()
	defer w.errMu.Unlock()
	return w.fatalErr
}

func (w *CoalescingWriter) setErr(err error) {
	if err == nil {
		return
	}
	w.errMu.Lock()
	if w.fatalErr == nil {
		w.fatalErr = err
	}
	w.errMu.Unlock()
}

func (w *CoalescingWriter) loop() {
	defer close(w.doneCh)

	ticker := time.NewTicker(defaultCheckpointTime)
	defer ticker.Stop()

	var pending []CompletedBlock
	var pendingBytes int64

	checkpoint := func() error {
		if len(pending) == 0 {
			return nil
		}
		// STRICT CRASH-SAFETY ORDER:
		// 1. WriteAt already completed above.
		// 2. Sync .nexora.part to stable storage BEFORE journaling.
		if err := w.file.Sync(); err != nil {
			return fmt.Errorf("sync part file: %w", err)
		}
		// 3. Commit verified CRC32C blocks to SQLite WAL.
		if w.journal != nil {
			if err := w.journal.CommitBlocks(w.downloadID, pending); err != nil {
				return fmt.Errorf("commit blocks to journal: %w", err)
			}
		}
		w.flushedBytes.Add(pendingBytes)
		pending = pending[:0]
		pendingBytes = 0
		return nil
	}

	handleWrite := func(req BlockWrite) error {
		if req.Release != nil {
			defer req.Release()
		}
		w.hookMu.RLock()
		hook := w.writeHook
		w.hookMu.RUnlock()
		if hook != nil {
			if err := hook(req.Offset, req.Data); err != nil {
				return err
			}
		}
		if err := w.writeAligned(req.Offset, req.Data); err != nil {
			return err
		}
		crc := ChecksumCRC32C(req.Data)
		pending = append(pending, CompletedBlock{
			DownloadID: w.downloadID,
			BlockIndex: req.BlockIndex,
			Offset:     req.Offset,
			Length:     int64(len(req.Data)),
			CRC32C:     crc,
			IfaceID:    req.IfaceID,
		})
		n := int64(len(req.Data))
		pendingBytes += n
		w.writtenBytes.Add(n)
		if pendingBytes >= w.checkpointBytes.Load() {
			return checkpoint()
		}
		return nil
	}
	processWrite := func(req BlockWrite) {
		if w.Err() != nil {
			if req.Release != nil {
				req.Release()
			}
		} else if err := handleWrite(req); err != nil {
			w.setErr(err)
		} else if req.ack != nil {
			if err := checkpoint(); err != nil {
				w.setErr(err)
			}
		}
		if req.ack != nil {
			req.ack <- w.Err()
		}
	}

	for {
		select {
		case req, ok := <-w.writeCh:
			if !ok {
				// Channel closed: drain any buffered flush and perform final checkpoint.
				if err := checkpoint(); err != nil {
					w.setErr(err)
				}
				return
			}
			processWrite(req)

		case fReq := <-w.flushCh:
			// Drain all currently queued writes first so Flush guarantees visibility.
			drainLoop := true
			for drainLoop {
				select {
				case req, ok := <-w.writeCh:
					if !ok {
						if err := checkpoint(); err != nil {
							w.setErr(err)
						}
						fReq.done <- w.Err()
						return
					}
					processWrite(req)
				default:
					drainLoop = false
				}
			}
			if w.Err() == nil {
				if err := checkpoint(); err != nil {
					w.setErr(err)
				}
			}
			fReq.done <- w.Err()

		case <-ticker.C:
			if w.Err() == nil {
				if err := checkpoint(); err != nil {
					w.setErr(err)
				}
			}
		}
	}
}

func (w *CoalescingWriter) writeAligned(offset int64, data []byte) error {
	pos := offset
	rem := data
	for len(rem) > 0 {
		chunk := rem
		if len(chunk) > writeChunkSize {
			chunk = chunk[:writeChunkSize]
		}
		n, err := w.file.WriteAt(chunk, pos)
		if err != nil {
			return fmt.Errorf("WriteAt(offset=%d, len=%d): %w", pos, len(chunk), err)
		}
		if n != len(chunk) {
			return fmt.Errorf("short WriteAt(offset=%d): wrote %d of %d", pos, n, len(chunk))
		}
		pos += int64(n)
		rem = rem[n:]
	}
	return nil
}

// FlushedBytes returns the total number of bytes synced and committed to WAL.
func (w *CoalescingWriter) FlushedBytes() int64 {
	return w.flushedBytes.Load()
}
