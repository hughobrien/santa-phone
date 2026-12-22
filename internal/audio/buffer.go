package audio

import "sync"

// FrameQueue is a concurrency-safe byte FIFO for pacing outbound PCM audio frames.
type FrameQueue struct {
	mu       sync.Mutex
	buf      []byte
	maxBytes int
}

// NewFrameQueue creates a FrameQueue. If maxBytes > 0, Push drops oldest bytes
// beyond maxBytes (aligned to 2-byte PCM samples) to cap playback latency.
func NewFrameQueue(maxBytes int) *FrameQueue {
	if maxBytes > 0 && maxBytes%2 != 0 {
		maxBytes--
	}
	return &FrameQueue{maxBytes: maxBytes}
}

// Push appends PCM bytes to the queue.
func (q *FrameQueue) Push(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.buf = append(q.buf, pcm...)
	if q.maxBytes > 0 && len(q.buf) > q.maxBytes {
		drop := len(q.buf) - q.maxBytes
		if drop%2 != 0 {
			drop++
		}
		if drop > len(q.buf) {
			drop = len(q.buf)
		}
		q.buf = append(q.buf[:0], q.buf[drop:]...)
	}
}

// PopFrame pops exactly len(dst) bytes into dst and returns true if enough audio
// is buffered. Otherwise returns false without mutating the queue.
func (q *FrameQueue) PopFrame(dst []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.buf) < len(dst) {
		return false
	}
	copy(dst, q.buf[:len(dst)])
	rem := len(q.buf) - len(dst)
	if rem == 0 {
		q.buf = q.buf[:0]
	} else {
		copy(q.buf, q.buf[len(dst):])
		q.buf = q.buf[:rem]
	}
	return true
}

// Clear drops all buffered audio immediately (used on barge-in / interruption).
func (q *FrameQueue) Clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.buf = q.buf[:0]
}

// Len returns the number of buffered bytes.
func (q *FrameQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.buf)
}
