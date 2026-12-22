// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package store defines what Skopos keeps: groups, their capture windows,
// captured requests and the counts of requests it did not record. The
// interface follows the use cases of the capture and UI roles instead of
// offering generic access to tables, so that every implementation enforces
// the same rules. The conformance tests in package storetest define the
// expected behavior.
package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/search"
)

// Errors that callers can test for with errors.Is.
var (
	// ErrNotFound means that the group or request does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict means that the change collides with the existing state,
	// such as a second group for the same host and path prefix, or an
	// order that does not name every group exactly once.
	ErrConflict = errors.New("conflict")
	// ErrInvalid means that a value is outside the range the store
	// accepts. Package group checks values before they reach the store;
	// this is the last line of defense.
	ErrInvalid = errors.New("invalid value")
)

// Limits that the store enforces.
const (
	MinLimit = 1
	MaxLimit = 10000
	// MaxGroups bounds the number of groups, because the capture role
	// checks every request against all of them.
	MaxGroups            = 200
	MaxResponseBodyBytes = 64 << 10
	MaxListRequests      = 1000
	// MaxListValueBytes bounds each of Proto, Method, Target, Path and Host in
	// a list, so that a list of hostile requests with huge heads cannot
	// take an unbounded amount of memory.
	MaxListValueBytes = 1024
	// MaxTrailingBytes bounds the bytes kept after the end of a request.
	MaxTrailingBytes = 4 << 10
	// MaxTLSBytes bounds what a request keeps of its ClientHello
	// (Request.TLSBytes). All of it comes from one ClientHello, which
	// crypto/tls reads up to 64 KiB, and takes no more room in the store
	// than on the wire, so that it is kept whole: the fingerprint, which
	// the ClientHello does not hold, is shorter than the fixed fields of
	// a ClientHello that the store does not keep.
	MaxTLSBytes = 64 << 10
)

// Responder selects how a group answers the requests it records.
type Responder string

// The responders that exist.
const (
	// ResponderStatic sends the same status, headers and body every time.
	ResponderStatic Responder = "static"
)

// Header is one header field of a configured response. A slice of them
// keeps order and duplicates.
type Header struct {
	Name  string
	Value string
}

// Response is the answer of a group to every request it records.
type Response struct {
	Responder Responder
	Status    int
	Headers   []Header
	Body      []byte
}

// GroupSpec holds the settings of a group that an analyst chooses.
type GroupSpec struct {
	// PathPrefix is the checked and normalized path prefix.
	PathPrefix string
	// Host is the checked host name in lower case without a default port,
	// or empty for any host.
	Host     string
	Limit    int
	Response Response
}

// Group is a group with its place in the order and its open capture window.
type Group struct {
	ID int64
	GroupSpec
	// Position is the place in the order, starting at 0. The first group
	// in the order that matches takes the request.
	Position  int
	CreatedAt time.Time
	// Window is the open capture window, or nil when the group is stopped.
	Window *Window
	// LastWindow is the newest capture window while the group is stopped,
	// so that a stopped group still shows what it captured; nil while the
	// group runs and for a group that never ran.
	LastWindow *Window
}

// Running reports whether the group records requests.
func (g *Group) Running() bool {
	return g.Window != nil
}

// LastStop says why the last capture window ended. It is empty while the
// group runs and for a group that never ran. The capture role uses it to
// count requests to a group that stopped at its limit as such, also after a
// restart.
func (g *Group) LastStop() StopReason {
	if g.LastWindow == nil {
		return ""
	}
	return g.LastWindow.StopReason
}

// StopReason says why a capture window ended.
type StopReason string

// The reasons a capture window ends.
const (
	StopManual StopReason = "manual"
	StopLimit  StopReason = "limit"
)

// Window is a capture window: the period from starting a group to its stop.
type Window struct {
	ID        int64
	GroupID   int64
	StartedAt time.Time
	// StoppedAt and StopReason are zero while the window is open.
	StoppedAt  time.Time
	StopReason StopReason
	// Limit is the limit of the group when the window started. A changed
	// limit applies from the next window on.
	Limit    int
	Captured int
}

// Open reports whether the window still records requests.
func (w *Window) Open() bool {
	return w.StopReason == ""
}

// RequestSummary holds what a list of captured requests shows. Values that
// come from the request are bytes as received; nil means that Skopos could
// not read the value, which differs from an empty value.
type RequestSummary struct {
	ID         int64
	GroupID    int64
	WindowID   int64
	ReceivedAt time.Time
	// PeerAddr is the address of the direct peer, formatted by Skopos.
	PeerAddr string
	// ClientAddr is the IP address of the client as Skopos believed it when
	// the request arrived: what a trusted proxy reported (see Proxy),
	// otherwise the address of the direct peer. It is empty when a trusted
	// proxy reported no client, and when the peer has no IP address.
	ClientAddr string
	// Proxy is what a trusted proxy reported; nil when the direct peer was
	// not one, so that every forwarding header is captured data only.
	Proxy  *Proxy
	Proto  []byte
	Method []byte
	Target []byte
	// Path is the path that the request was matched by: decoded from
	// Target, but not cleaned. It is nil when Target has no path.
	Path []byte
	Host []byte
	// HeadSize is the real size of the request line and headers.
	HeadSize int64
	// BodySize is the real size of the body or, if BodySizeExact is false,
	// a lower bound.
	BodySize      int64
	BodySizeExact bool
	// BodyStored is the number of body bytes that were kept. The body was
	// truncated when it is smaller than BodySize.
	BodyStored int64
	// TrailingSize is the number of bytes that arrived on the connection
	// after the end of the request and before Skopos answered: pipelined
	// or smuggled requests. Request.Trailing keeps at most
	// MaxTrailingBytes of them.
	TrailingSize int64
	// TLS describes the connection the request arrived on, nil for a
	// connection without TLS.
	TLS *TLS
	// Shortened reports that a list cut Proto, Method, Target, Path, Host
	// or the server name of TLS to MaxListValueBytes. Request returns them
	// whole.
	Shortened bool
	// ParseError is a code set by Skopos when the request did not parse,
	// empty otherwise. It never contains captured data.
	ParseError string
	// ResponseStatus is the status Skopos answered with, or 0 if it closed
	// the connection without an answer.
	ResponseStatus int
	// IndexVersion is the version of the analysis that Findings, Anomalies
	// and the search index of the request come from, 0 before it ran.
	IndexVersion int
	// Findings and Anomalies are the codes the analysis stored for the
	// request, each once, in order. The detail of a request computes them
	// again from the raw bytes.
	Findings  []string
	Anomalies []string
}

// Request is a captured request with its raw bytes. Structure such as the
// header list, query parameters and cookies is derived from Head when it is
// read, so that it never disagrees with the raw bytes.
type Request struct {
	RequestSummary
	// Head is the request line and headers as received, at most as many
	// bytes as the limit allowed.
	Head []byte
	// Body is the body as it arrived on the connection, with the framing
	// of a chunked transfer coding.
	Body []byte
	// Trailing holds the first bytes after the end of the request.
	Trailing []byte
	// ALPN holds the application protocols the client offered in its
	// ClientHello, in its order, as received; nil without TLS or without
	// the extension. Lists leave it out.
	ALPN [][]byte
	// Hello holds the lists of the ClientHello that TLS.JA4 was computed
	// from; nil when it was not computed. Lists leave it out.
	Hello *ClientHello
}

// Proxy is what a trusted proxy reported about the client of a request,
// as package forwarded read it when the request arrived.
type Proxy struct {
	// Header is the lower-case name of the field that was believed.
	Header string
	// Problem says why no client address was read, empty when one was.
	Problem string
	// Proto is "http", "https" or empty when the proxy reported no valid
	// scheme.
	Proto string
	// Host is the host the proxy reported, empty for none.
	Host string
}

// Check reports a value the store does not accept, wrapped in ErrInvalid.
func (p *Proxy) Check(clientAddr string) error {
	switch {
	case p.Header == "" || len(p.Header) > 64 || strings.ContainsFunc(p.Header, notFieldNameChar):
		return fmt.Errorf("%w: the proxy header must be a lower-case field name", ErrInvalid)
	case p.Problem != "" && !slices.Contains(forwarded.Problems, p.Problem):
		return fmt.Errorf("%w: unknown proxy problem %q", ErrInvalid, p.Problem)
	case (p.Problem == "") != (clientAddr != ""):
		return fmt.Errorf("%w: a proxy reports a client or a problem", ErrInvalid)
	case p.Proto != "" && p.Proto != "http" && p.Proto != "https":
		return fmt.Errorf("%w: the scheme of a proxy must be http or https", ErrInvalid)
	case len(p.Host) > forwarded.MaxHostBytes || strings.ContainsFunc(p.Host, notHostChar):
		return fmt.Errorf("%w: the host of a proxy must be a host name or address of at most %d bytes", ErrInvalid, forwarded.MaxHostBytes)
	}
	return nil
}

// notFieldNameChar reports a character that a lower-case field name never
// holds: anything but a token character of RFC 9110 without capitals, as the
// schema checks it.
func notFieldNameChar(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', '0' <= r && r <= '9':
		return false
	}
	return !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
}

// notHostChar reports a character that a host of a proxy report never
// holds: anything but ASCII letters, digits and "._:[]-".
func notHostChar(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return false
	}
	return !strings.ContainsRune("._:[]-", r)
}

// ValidClientAddr reports whether s is an IP address in the form Skopos
// writes it: without a zone, IPv4 not mapped into IPv6.
func ValidClientAddr(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Zone() == "" && !a.Is4In6() && a.String() == s
}

// ClientHello holds lists of the ClientHello of a request, in the order
// the client sent them, GREASE values included.
type ClientHello struct {
	CipherSuites     []uint16
	Extensions       []uint16
	SignatureSchemes []uint16
}

// TLS describes the TLS connection of a captured request. Version and
// CipherSuite are the code points crypto/tls negotiated.
type TLS struct {
	Version     uint16
	CipherSuite uint16
	// ServerName is the server name (SNI) the client sent, as received;
	// nil if it sent none.
	ServerName []byte
	// JA4 is the fingerprint of the ClientHello, "" when it was not
	// computed: the setting was off when the request arrived.
	JA4 string
}

// TLSBytes returns the bytes r keeps of its ClientHello: the server name,
// the offered application protocols, each with the byte of its length, the
// fingerprint and the lists of Hello, two bytes a value, as they are
// stored. They count towards the stored bytes.
func (r *Request) TLSBytes() int64 {
	var n int64
	if r.TLS != nil {
		n += int64(len(r.TLS.ServerName)) + int64(len(r.TLS.JA4))
	}
	for _, p := range r.ALPN {
		n += 1 + int64(len(p))
	}
	if h := r.Hello; h != nil {
		n += 2 * int64(len(h.CipherSuites)+len(h.Extensions)+len(h.SignatureSchemes))
	}
	return n
}

// Settings are the settings of the instance that analysts change in the
// web UI.
type Settings struct {
	// JA4 computes and keeps the fingerprint of the ClientHello, and the
	// lists it is computed from, for each request that arrives over TLS.
	JA4 bool
}

// DropReason says why a request was not recorded.
type DropReason string

// The reasons a request is not recorded.
const (
	// DropQueueFull: the queue to the store was full.
	DropQueueFull DropReason = "queue_full"
	// DropStorageFull: the stored bytes reached their limit.
	DropStorageFull DropReason = "storage_full"
	// DropGroupStopped: the matching group was stopped.
	DropGroupStopped DropReason = "group_stopped"
	// DropLimitReached: the capture window of the matching group was full.
	DropLimitReached DropReason = "limit_reached"
	// DropNoGroup: no group matched.
	DropNoGroup DropReason = "no_group"
	// DropConnectionLimit: the capture listener had as many connections
	// as it accepts, and closed a new one at once.
	DropConnectionLimit DropReason = "connection_limit"
	// DropMalformed: net/http rejected the request and answered it
	// itself, and the own parser failed on it, so that it could not be
	// matched to a group.
	DropMalformed DropReason = "malformed"
	// DropIncomplete: the connection ended or timed out before the head of
	// a request was complete.
	DropIncomplete DropReason = "incomplete"
	// DropStoreError: the request was accepted for recording, but writing
	// its batch to the store failed.
	DropStoreError DropReason = "store_error"
	// DropTLSHandshake: a client sent bytes to the HTTPS listener, but the
	// TLS handshake failed or did not finish, so that no request could be
	// read.
	DropTLSHandshake DropReason = "tls_handshake"
)

// Grouped reports whether a count of r belongs to a group. Counts of the
// other reasons arise before a request is matched, or for none at all.
func (r DropReason) Grouped() (required, allowed bool) {
	switch r {
	case DropGroupStopped, DropLimitReached, DropStoreError:
		return true, true
	case DropQueueFull, DropStorageFull:
		return false, true
	default:
		return false, false
	}
}

// Drop counts requests that were not recorded for one reason and group
// since the last batch.
type Drop struct {
	Reason DropReason
	// GroupID is 0 when the request matched no group.
	GroupID int64
	Count   int64
	// At is when the last of these requests arrived.
	At time.Time
}

// Batch is what the capture role writes in one transaction. The store sets
// the ID and BodyStored of each request itself and ignores Shortened.
type Batch struct {
	Requests []Request
	Drops    []Drop
}

// RequestFilter selects captured requests for a list. Every condition that
// is set must hold.
type RequestFilter struct {
	// GroupID restricts the list to one group; 0 lists all groups.
	GroupID int64
	// BeforeID continues a list after its last entry; 0 starts with the
	// newest request.
	BeforeID int64
	// AfterID restricts the list to requests newer than this one, so that
	// a client learns what arrived since the top of its list; 0 means no
	// lower bound. It combines with BeforeID.
	AfterID int64
	// Limit is the maximum number of entries, at most MaxListRequests.
	Limit int

	// Search restricts the list to requests whose indexed text contains
	// it: a term in the form of search.Term.String. Requests the analysis
	// has not indexed yet are not found.
	Search string
	// Method restricts the list to requests with exactly this method; nil
	// means any.
	Method []byte
	// Since and Until restrict the time of arrival to [Since, Until); a
	// zero time means no bound.
	Since, Until time.Time
	// MinBodySize and MaxBodySize bound the real size of the body; nil
	// means no bound.
	MinBodySize, MaxBodySize *int64
	// Finding and Anomaly restrict the list to requests for which the
	// analysis stored this code; empty means any.
	Finding, Anomaly string
	// CodeSets restrict the list to requests that have at least one code
	// of every set, at most MaxCodeSets of them.
	CodeSets []CodeSet
	// JA4 restricts the list to requests with exactly this fingerprint;
	// empty means any.
	JA4 string
	// Client restricts the list to requests whose ClientAddr is this
	// address, in the form of ValidClientAddr; empty means any.
	Client string
}

// CodeSet is a set of codes of findings and anomalies, of which a request
// must have at least one. It is not empty; each kind holds at most MaxCodes.
type CodeSet struct {
	Findings, Anomalies []string
}

// MaxCodeSets bounds RequestFilter.CodeSets.
const MaxCodeSets = 16

// check reports a set the store does not accept.
func (c CodeSet) check() bool {
	if len(c.Findings)+len(c.Anomalies) == 0 || len(c.Findings) > MaxCodes || len(c.Anomalies) > MaxCodes {
		return false
	}
	for _, code := range append(slices.Clip(c.Findings), c.Anomalies...) {
		if !ValidCode(code) {
			return false
		}
	}
	return true
}

// Bounds of an IndexEntry.
const (
	// MaxCodes bounds the codes of one kind of one request.
	MaxCodes = 64
	// MaxIndexTextBytes bounds each text of one request. The head is the
	// largest: at most 1 MiB and what net/http reads beyond.
	MaxIndexTextBytes = 2 << 20
	// MaxSearchBytes bounds the term of RequestFilter.Search.
	MaxSearchBytes = 1024
)

// IndexEntry is what the analysis derived from one captured request, for
// the search and the filters of the list. The text comes from package
// search; the store keeps it as given and finds terms in it exactly.
type IndexEntry struct {
	RequestID int64
	// Findings and Anomalies are codes of letters a to z, digits and
	// underscores, at most MaxCodes each.
	Findings  []string
	Anomalies []string
	// HeadText, BodyText, DecodedText and DecompressedText are the text of
	// the head, of the body as received, of the decoded data of a chunked
	// body and of the body without its content codings.
	HeadText, BodyText, DecodedText, DecompressedText string
}

// PurgeState is the result of one step of Store.Purge.
type PurgeState int

const (
	// PurgeMore means that the step did its part and more is left.
	PurgeMore PurgeState = iota
	// PurgeBlocked means that a reader was in the way.
	PurgeBlocked
	// PurgeDone means that nothing is left that Purge can remove.
	PurgeDone
)

// Store keeps the state of Skopos. All methods are safe for concurrent use.
type Store interface {
	// CreateGroup adds a stopped group. It goes to the end of the order,
	// but above the first group on "/", which catches the rest. With
	// MaxGroups groups, it fails with ErrConflict.
	CreateGroup(ctx context.Context, spec GroupSpec) (Group, error)
	// UpdateGroup changes the settings of a group. An open window keeps
	// the limit it started with.
	UpdateGroup(ctx context.Context, id int64, spec GroupSpec) (Group, error)
	// DeleteGroup removes a group with its windows, requests and counts,
	// and returns the number of requests it removed. Like EmptyGroup, it
	// may remove the requests step by step.
	DeleteGroup(ctx context.Context, id int64) (int64, error)
	// EmptyGroup removes the requests the group holds at the time of the
	// call. The group, its windows with what they counted, and its counts
	// of requests that were not recorded stay. It may work in several
	// transactions, so that a large group does not keep WriteBatch
	// waiting; when it fails, it returns how many requests are gone
	// already, and calling it again removes the rest.
	EmptyGroup(ctx context.Context, id int64) (int64, error)
	// Groups lists all groups in their order.
	Groups(ctx context.Context) ([]Group, error)
	// GroupRequestCounts returns the number of stored requests of each
	// group that has any.
	GroupRequestCounts(ctx context.Context) (map[int64]int64, error)
	// ReorderGroups puts the groups in the order of ids, which must name
	// every group exactly once.
	ReorderGroups(ctx context.Context, ids []int64) error

	// StartGroup opens a capture window with the full limit. A group that
	// is already running keeps its window.
	StartGroup(ctx context.Context, id int64) (Window, error)
	// StopGroup closes the open window of a group. Stopping a stopped
	// group changes nothing.
	StopGroup(ctx context.Context, id int64) error
	// StartAll and StopAll do the same for every group, in one
	// transaction.
	StartAll(ctx context.Context) error
	StopAll(ctx context.Context) error

	// WriteBatch stores captured requests and counts of dropped ones in
	// one transaction. It counts each request in its window and closes a
	// window that reaches its limit. Requests and counts of a group that
	// was deleted in the meantime are discarded. It returns the ID of
	// each request in the order of the batch, 0 for a discarded one.
	WriteBatch(ctx context.Context, b Batch) ([]int64, error)

	// Request returns a captured request with its raw bytes.
	Request(ctx context.Context, id int64) (Request, error)
	// Requests lists captured requests, newest first, without raw bytes.
	Requests(ctx context.Context, f RequestFilter) ([]RequestSummary, error)
	// DeleteRequests removes at most MaxListRequests requests and returns
	// how many there were; an ID without a request is no error. A window
	// keeps what it counted, so that deleting makes no room in it. It may
	// work in several transactions, as EmptyGroup.
	DeleteRequests(ctx context.Context, ids []int64) (int64, error)
	// Purge removes what deleted requests left behind in the files of the
	// store, such as their text in the index of the search, as far as the
	// store can, in steps that keep WriteBatch waiting only for a moment. The caller calls it
	// again until it reports PurgeDone, at once after PurgeMore and after
	// a pause after PurgeBlocked. It keeps no state of its own, so that a
	// purge that a restart interrupted goes on.
	Purge(ctx context.Context) (PurgeState, error)
	// IndexBacklog returns, in ascending order, at most limit IDs above
	// after of requests that have no index entry of this version.
	IndexBacklog(ctx context.Context, version int, after int64, limit int) ([]int64, error)
	// WriteIndex stores the entries in one transaction, replacing older
	// entries of the same requests. Entries of requests that were deleted
	// in the meantime are discarded.
	WriteIndex(ctx context.Context, version int, entries []IndexEntry) error
	// CountRequests returns the number of stored requests with an ID above
	// after.
	CountRequests(ctx context.Context, after int64) (int64, error)
	// Window returns a capture window.
	Window(ctx context.Context, id int64) (Window, error)
	// Drops returns the counts of requests that were not recorded.
	Drops(ctx context.Context) ([]Drop, error)
	// StoredBytes returns the bytes of captured requests that the store
	// keeps: heads, bodies, trailing bytes and the bytes of their
	// ClientHello (Request.TLSBytes), without the overhead of the
	// database. The capture role bounds this sum.
	StoredBytes(ctx context.Context) (int64, error)

	// Settings returns the settings of the instance. A new store has the
	// defaults: JA4 on.
	Settings(ctx context.Context) (Settings, error)
	// UpdateSettings replaces the settings and returns them as stored.
	UpdateSettings(ctx context.Context, s Settings) (Settings, error)

	// Close releases the store. Calls after Close fail.
	Close() error
}

// Check reports a filter the store does not accept, wrapped in ErrInvalid.
func (f RequestFilter) Check() error {
	switch {
	case f.Limit < 1 || f.Limit > MaxListRequests:
		return fmt.Errorf("%w: list limit must be from 1 to %d", ErrInvalid, MaxListRequests)
	case f.GroupID < 0 || f.BeforeID < 0 || f.AfterID < 0:
		return fmt.Errorf("%w: IDs must not be negative", ErrInvalid)
	case f.Search != "" && (len(f.Search) > MaxSearchBytes || !search.IsText(f.Search) ||
		utf8.RuneCountInString(f.Search) < search.MinTermRunes):
		// The index holds no shorter sequence, and a control character
		// would let a term span two runs of text.
		return fmt.Errorf("%w: search term must be text of %d characters or more", ErrInvalid, search.MinTermRunes)
	case len(f.Method) > MaxListValueBytes:
		return fmt.Errorf("%w: method must not be longer than %d bytes", ErrInvalid, MaxListValueBytes)
	case f.MinBodySize != nil && *f.MinBodySize < 0, f.MaxBodySize != nil && *f.MaxBodySize < 0:
		return fmt.Errorf("%w: body sizes must not be negative", ErrInvalid)
	case f.Finding != "" && !ValidCode(f.Finding), f.Anomaly != "" && !ValidCode(f.Anomaly):
		return fmt.Errorf("%w: codes must be letters a to z, digits and underscores", ErrInvalid)
	case len(f.CodeSets) > MaxCodeSets || slices.ContainsFunc(f.CodeSets, func(c CodeSet) bool { return !c.check() }):
		return fmt.Errorf("%w: code sets must hold 1 to %d valid codes of each kind, at most %d sets", ErrInvalid, MaxCodes, MaxCodeSets)
	case f.JA4 != "" && !ja4.Valid(f.JA4):
		return fmt.Errorf("%w: JA4 must be a fingerprint such as t13d1516h2_8daaf6152771_e5627efa2ab1", ErrInvalid)
	case f.Client != "" && !ValidClientAddr(f.Client):
		return fmt.Errorf("%w: client must be an IP address such as 192.0.2.1", ErrInvalid)
	}
	return nil
}

// Check reports an entry the store does not accept, wrapped in ErrInvalid.
func (e *IndexEntry) Check() error {
	if e.RequestID <= 0 {
		return fmt.Errorf("%w: request ID is required", ErrInvalid)
	}
	for _, codes := range [][]string{e.Findings, e.Anomalies} {
		if len(codes) > MaxCodes {
			return fmt.Errorf("%w: at most %d codes of a kind", ErrInvalid, MaxCodes)
		}
		for _, c := range codes {
			if !ValidCode(c) {
				return fmt.Errorf("%w: codes must be letters a to z, digits and underscores", ErrInvalid)
			}
		}
	}
	for _, t := range []string{e.HeadText, e.BodyText, e.DecodedText, e.DecompressedText} {
		if len(t) > MaxIndexTextBytes || !ValidText(t) {
			return fmt.Errorf("%w: index text must be valid UTF-8 without NUL, at most %d bytes", ErrInvalid, MaxIndexTextBytes)
		}
	}
	return nil
}

// Check reports values outside the ranges the store accepts, wrapped in
// ErrInvalid. The rules of paths, hosts and response headers belong to
// package group; the store only rejects what it cannot keep faithfully and
// what would get past its own uniqueness rules.
func (s GroupSpec) Check() error {
	switch {
	case s.PathPrefix == "" || len(s.PathPrefix) > 1024:
		return fmt.Errorf("%w: path prefix must have 1 to 1024 bytes", ErrInvalid)
	case !ValidText(s.PathPrefix):
		return fmt.Errorf("%w: path prefix must be valid UTF-8 without NUL", ErrInvalid)
	case len(s.Host) > 260:
		return fmt.Errorf("%w: host must not be longer than 260 bytes", ErrInvalid)
	case !ValidText(s.Host) || strings.ToLower(s.Host) != s.Host:
		// Two spellings of one host would get past the uniqueness of
		// host and prefix.
		return fmt.Errorf("%w: host must be valid UTF-8 in lower case without NUL", ErrInvalid)
	case s.Limit < MinLimit || s.Limit > MaxLimit:
		return fmt.Errorf("%w: limit must be from %d to %d", ErrInvalid, MinLimit, MaxLimit)
	case s.Response.Responder != ResponderStatic:
		return fmt.Errorf("%w: unknown responder %q", ErrInvalid, s.Response.Responder)
	case s.Response.Status < 200 || s.Response.Status > 599:
		return fmt.Errorf("%w: response status must be from 200 to 599", ErrInvalid)
	case len(s.Response.Body) > MaxResponseBodyBytes:
		return fmt.Errorf("%w: response body must not be longer than %d bytes", ErrInvalid, MaxResponseBodyBytes)
	}
	for _, h := range s.Response.Headers {
		if !ValidText(h.Name) || !ValidText(h.Value) {
			return fmt.Errorf("%w: response headers must be valid UTF-8 without NUL", ErrInvalid)
		}
	}
	return nil
}

// ValidCode reports whether s is a code of the analysis: 1 to 64 letters a
// to z, digits and underscores.
func ValidCode(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// ValidText reports whether s can be kept in a text column of every store:
// PostgreSQL rejects invalid UTF-8 and NUL in text, and JSON would replace
// invalid UTF-8 silently. Captured values are bytes and never pass through
// this check.
func ValidText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
