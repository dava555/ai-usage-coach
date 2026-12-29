// Adapted from AgentsView v0.53.0, internal/parser/linereader.go.
// Copyright (c) 2026 Kenn Software LLC. MIT, see third_party/agentsview/LICENSE.
// Retains the bounded byte reader. File discovery, JSON validation and offset
// policy are implemented separately by the live collector.
package capture

import (
	"bufio"
	"context"
	"errors"
	"io"
	"sync"
)

const initialScanBufSize = 64 * 1024

// countingReader wraps an io.Reader and counts bytes read.
type countingReader struct {
	ctx context.Context
	r   io.Reader
	n   int64
}

func (cr *countingReader) Read(p []byte) (int, error) {
	if cr.ctx != nil {
		if err := cr.ctx.Err(); err != nil {
			return 0, err
		}
	}
	n, err := cr.r.Read(p)
	cr.n += int64(n)
	return n, err
}

// lineReader reads JSONL files line by line, skipping lines that
// exceed maxLen rather than aborting. The buffer starts small and
// grows on demand up to maxLen. After iteration, call Err() to
// check for I/O errors (as opposed to normal EOF) and SkippedLines()
// to count records the caller never saw.
type lineReader struct {
	r            *bufio.Reader
	cr           *countingReader
	maxLen       int
	buf          []byte
	err          error
	bytesRead    int64 // total bytes consumed (from countingReader)
	terminated   bool  // the returned line ended with a newline
	skippedLines int   // oversized records dropped before reaching the caller
}

const maxPooledLineBufferSize = 256 << 10

var lineReaderPool = sync.Pool{
	New: func() any {
		cr := new(countingReader)
		return &lineReader{
			r:  bufio.NewReaderSize(cr, initialScanBufSize),
			cr: cr,
		}
	},
}

func newLineReader(r io.Reader, maxLen int) *lineReader {
	return newLineReaderContext(context.Background(), r, maxLen)
}

func newLineReaderContext(
	ctx context.Context, r io.Reader, maxLen int,
) *lineReader {
	lr := lineReaderPool.Get().(*lineReader)
	lr.cr.ctx = ctx
	lr.cr.r = r
	lr.cr.n = 0
	lr.r.Reset(lr.cr)
	lr.maxLen = maxLen
	lr.buf = lr.buf[:0]
	lr.err = nil
	lr.bytesRead = 0
	lr.terminated = false
	lr.skippedLines = 0
	return lr
}

func releaseLineReader(lr *lineReader) {
	// Do not let an exceptional long line pin a multi-megabyte backing
	// array. sync.Pool may discard the remaining workspace at any GC.
	if cap(lr.buf) > maxPooledLineBufferSize {
		lr.buf = nil
	} else {
		lr.buf = lr.buf[:0]
	}
	lr.r.Reset(nil)
	lr.cr.ctx = nil
	lr.cr.r = nil
	lr.cr.n = 0
	lr.maxLen = 0
	lr.err = nil
	lr.bytesRead = 0
	lr.terminated = false
	lr.skippedLines = 0
	lineReaderPool.Put(lr)
}

// nextBytes returns the next line as storage borrowed from the reader. The
// bytes remain valid only until the next call. Callers that retain a line must
// copy it; callers that only classify or discard it can avoid allocating a
// string proportional to the source record.
func (lr *lineReader) nextBytes() ([]byte, bool) {
	for {
		line, err := lr.readLineBytes()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				lr.err = err
			}
			return nil, false
		}
		if len(line) != 0 {
			return line, true
		}
		// Empty line or skipped oversized line — continue.
	}
}

// Err returns the first non-EOF read error encountered, or nil.
func (lr *lineReader) Err() error {
	return lr.err
}

// SkippedLines returns how many records the reader dropped without
// returning them, because they exceeded maxLen. Blank lines are not
// counted. Session parsers add this to ParsedSession.MalformedLines so
// a session that lost records does not look complete; parsers that
// require complete input reject the source when it is nonzero.
func (lr *lineReader) SkippedLines() int {
	return lr.skippedLines
}

// readLine reads a full line, returning "" for blank/oversized
// lines and a non-nil error only at EOF or read failure.
// updateBytesRead computes total bytes consumed by
// subtracting any buffered-but-not-consumed data from the
// countingReader total.
func (lr *lineReader) updateBytesRead() {
	if lr.cr != nil {
		lr.bytesRead = lr.cr.n - int64(lr.r.Buffered())
	}
}

func (lr *lineReader) readLineBytes() ([]byte, error) {
	start := lr.bytesRead
	lr.terminated = false
	lr.buf = lr.buf[:0]
	oversized := false

	for {
		chunk, isPrefix, err := lr.r.ReadLine()
		if err != nil {
			if len(lr.buf) > 0 && err == io.EOF {
				lr.updateBytesRead()
				break
			}
			return nil, err
		}

		if oversized {
			if !isPrefix {
				lr.updateBytesRead()
				return nil, nil // done skipping
			}
			continue
		}

		// ReadLine's common case is a complete line backed by the
		// bufio.Reader buffer. Convert it directly instead of allocating
		// a second initialScanBufSize scratch buffer for every file.
		if len(lr.buf) == 0 && !isPrefix {
			lr.updateBytesRead()
			lr.terminated = lr.bytesRead-start > int64(len(chunk))
			if len(chunk) > lr.maxLen {
				lr.skippedLines++
				return nil, nil
			}
			return chunk, nil
		}

		if need := len(lr.buf) + len(chunk); need > cap(lr.buf) {
			// Double the buffer. append grows a large slice by a quarter,
			// which reallocated about five times a multi-megabyte line's
			// length for each file.
			nextCap := max(cap(lr.buf)*2, need, initialScanBufSize)
			if lr.maxLen > 0 && nextCap > lr.maxLen+1 {
				nextCap = max(lr.maxLen+1, need)
			}
			grown := make([]byte, len(lr.buf), nextCap)
			copy(grown, lr.buf)
			lr.buf = grown
		}
		lr.buf = append(lr.buf, chunk...)

		if len(lr.buf) > lr.maxLen {
			lr.skippedLines++
			oversized = true
			lr.buf = lr.buf[:0]
			if !isPrefix {
				lr.updateBytesRead()
				return nil, nil
			}
			continue
		}

		if !isPrefix {
			lr.updateBytesRead()
			break
		}
	}

	lr.terminated = lr.bytesRead-start > int64(len(lr.buf))
	return lr.buf, nil
}
