// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"bytes"
	"context"
	"net"
	"sync"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

// framer tells where the body of a request ends in the bytes after its head.
type framer interface {
	// Write consumes the next bytes and returns how many belong to the
	// body and whether the body ends within them.
	Write(p []byte) (n int, done bool)
	Done() bool
	Err() error
}

// lengthFramer frames a body by its Content-Length.
type lengthFramer struct{ remain int64 }

func (f *lengthFramer) Write(p []byte) (int, bool) {
	k := min(int64(len(p)), f.remain)
	f.remain -= k
	return int(k), f.remain == 0
}

func (f *lengthFramer) Done() bool { return f.remain == 0 }
func (f *lengthFramer) Err() error { return nil }

// connLimits bound the bytes a connection keeps.
type connLimits struct {
	// head is what a connection keeps before its handler runs: the head
	// limit of net/http with the slack it reads beyond it.
	head int
	// body is the number of body bytes kept.
	body int64
}

// Conn records the bytes a client sends on one connection, within limits.
// net/http reads through it; the handler learns the bytes from it. The
// capture listener keeps no connection alive, so all bytes belong to one
// request: its head, its body as framed on the wire, and what followed.
//
// Before the handler runs, Conn keeps the first bytes, which hold the head.
// The handler then tells it where the head ends and how the body is framed,
// and Conn sorts every byte from there on into body and trailing bytes,
// counting all and keeping the first ones. A request that net/http rejects
// never reaches the handler; Conn hands it to reject when it closes.
type Conn struct {
	net.Conn
	limits  connLimits
	drops   *Drops
	reject  func(*Conn)
	release func()
	once    sync.Once

	mu       sync.Mutex
	first    time.Time
	now      func() time.Time
	pre      []byte // the bytes before tracking starts, at most limits.head
	total    int64
	handled  bool // a handler runs for the request
	answered bool // net/http wrote to the connection before a handler ran
	status   int  // the status of that answer, 0 if it had none

	tracking     bool
	finished     bool
	headEnd      int
	frame        framer
	bodyDone     bool
	body         []byte
	bodySize     int64
	trailing     []byte
	trailingSize int64
}

// Read reads from the connection and records what it read.
func (c *Conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.mu.Lock()
		c.record(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

// Write writes to the connection. A write before a handler runs is an
// answer of net/http itself to a request it rejected.
func (c *Conn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if !c.handled {
		if !c.answered {
			c.status = answerStatus(p)
		}
		c.answered = true
	}
	c.mu.Unlock()
	return c.Conn.Write(p)
}

// answerStatus returns the status code at the start of an answer that
// net/http wrote itself ("HTTP/1.1 400 Bad Request..."), 0 if there is none.
func answerStatus(p []byte) int {
	if len(p) < 12 || !bytes.HasPrefix(p, []byte("HTTP/1.")) || p[8] != ' ' {
		return 0
	}
	n := 0
	for _, d := range p[9:12] {
		if d < '0' || d > '9' {
			return 0
		}
		n = n*10 + int(d-'0')
	}
	if n < 100 {
		return 0
	}
	return n
}

// Close closes the connection, and the first time also ends what it
// recorded. A connection that sent bytes but never reached a handler goes
// to reject if net/http answered it, and is counted as incomplete if it
// ended before the head was complete. Both happen after the close, so that
// not even the time of the close depends on whether a group recorded the
// request.
func (c *Conn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		defer c.release()
		c.mu.Lock()
		handled, total, answered := c.handled, c.total, c.answered
		c.mu.Unlock()
		switch {
		case handled || total == 0:
		case answered:
			c.reject(c)
		default:
			c.drops.Add(store.DropIncomplete, 0)
		}
	})
	return err
}

// CloseWrite half-closes the connection if the connection below can. net/http
// does so before it closes a connection with bytes left unread, such as
// after a 431: closed at once, the kernel would reset the connection and
// could discard the answer before the client reads it.
func (c *Conn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *Conn) record(b []byte) {
	if c.first.IsZero() {
		c.first = c.now()
	}
	c.total += int64(len(b))
	switch {
	case c.finished:
	case !c.tracking:
		if room := c.limits.head - len(c.pre); room > 0 {
			c.pre = append(c.pre, b[:min(room, len(b))]...)
		}
	default:
		c.sort(b)
	}
}

// sort puts bytes after the head into the body until the framer ends it,
// and the rest into the trailing bytes. Once the framing is broken, every
// further byte counts as body: there is no telling where it ends.
func (c *Conn) sort(b []byte) {
	if !c.bodyDone {
		n, done := c.frame.Write(b)
		if c.frame.Err() != nil {
			n, done = len(b), false
		}
		if room := c.limits.body - int64(len(c.body)); room > 0 {
			c.body = append(c.body, b[:min(int64(n), room)]...)
		}
		c.bodySize += int64(n)
		if !done {
			return
		}
		c.bodyDone = true
		b = b[n:]
	}
	c.trailingSize += int64(len(b))
	if room := store.MaxTrailingBytes - len(c.trailing); room > 0 {
		c.trailing = append(c.trailing, b[:min(room, len(b))]...)
	}
}

// markHandled records that a handler runs for the request.
func (c *Conn) markHandled() {
	c.mu.Lock()
	c.handled = true
	c.mu.Unlock()
}

// head returns the bytes kept so far, which hold the whole head when the
// handler runs. The slice stays valid: later bytes are only appended.
func (c *Conn) head() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pre[:len(c.pre):len(c.pre)]
}

// startBody tells the connection where the head ends and how the body is
// framed. The bytes kept beyond the head are sorted at once. bodyBound is
// the most body bytes the request can have kept; the buffer for them is
// allocated once, so that it does not grow past what it holds.
func (c *Conn) startBody(headEnd int, f framer, bodyBound int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := min(bodyBound, c.limits.body); n > 0 {
		c.body = make([]byte, 0, n)
	}
	headEnd = min(max(headEnd, 0), len(c.pre))
	rest := c.pre[headEnd:]
	c.pre = c.pre[:headEnd:headEnd]
	c.tracking, c.headEnd, c.frame, c.bodyDone = true, headEnd, f, f.Done()
	c.sort(rest)
}

// recording is what a connection recorded for its request.
type recording struct {
	first        time.Time
	head         []byte
	body         []byte
	bodySize     int64
	bodyDone     bool
	framingErr   error
	trailing     []byte
	trailingSize int64
}

// finish ends recording and returns what was recorded. Later bytes are
// counted but not kept.
func (c *Conn) finish() recording {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finished = true
	r := recording{
		first: c.first, head: c.pre[:c.headEnd], body: c.body, bodySize: c.bodySize,
		bodyDone: c.bodyDone, trailing: c.trailing, trailingSize: c.trailingSize,
	}
	if c.frame != nil {
		r.framingErr = c.frame.Err()
	}
	return r
}

// rejection is what a connection recorded of a request that net/http
// rejected: the bytes it kept, which hold the head as far as it arrived, and
// the answer of net/http.
type rejection struct {
	first  time.Time
	kept   []byte
	total  int64
	status int
}

// rejected ends recording and returns what was recorded of a request that
// net/http answered itself. The kept bytes stay valid: later bytes are
// counted but not kept.
func (c *Conn) rejected() rejection {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finished = true
	return rejection{first: c.first, kept: c.pre[:len(c.pre):len(c.pre)], total: c.total, status: c.status}
}

type connKey struct{}

// connContext puts the recording connection into the context of its
// requests, where the handler finds it.
func connContext(ctx context.Context, c net.Conn) context.Context {
	if rc, ok := c.(*Conn); ok {
		return context.WithValue(ctx, connKey{}, rc)
	}
	return ctx
}

func connFrom(ctx context.Context) *Conn {
	c, _ := ctx.Value(connKey{}).(*Conn)
	return c
}

// listener accepts at most max connections at a time. A connection beyond
// that is accepted and closed at once, and counted, instead of being left
// in the backlog of the kernel, where it would be dropped without a trace.
type listener struct {
	net.Listener
	slots  chan struct{}
	limits connLimits
	drops  *Drops
	reject func(*Conn)
	now    func() time.Time
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &Conn{
				Conn: c, limits: l.limits, drops: l.drops, reject: l.reject, now: l.now,
				release: func() { <-l.slots },
			}, nil
		default:
			_ = c.Close()
			l.drops.Add(store.DropConnectionLimit, 0)
		}
	}
}
