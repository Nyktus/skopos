// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/store"
)

// WriteBatch stores a batch in one transaction.
func (s *Store) WriteBatch(ctx context.Context, b store.Batch) ([]int64, error) {
	for i := range b.Requests {
		if err := checkRequest(&b.Requests[i]); err != nil {
			return nil, fmt.Errorf("request %d of the batch: %w", i, err)
		}
	}
	for i, d := range b.Drops {
		if err := checkDrop(d); err != nil {
			return nil, fmt.Errorf("drop %d of the batch: %w", i, err)
		}
	}

	ids := make([]int64, len(b.Requests))
	err := s.tx(ctx, func(tx *sql.Tx) error {
		drops := slices.Clone(b.Drops)
		for i := range b.Requests {
			r := &b.Requests[i]
			id, err := insertRequest(ctx, tx, r)
			if err != nil {
				return err
			}
			switch id {
			case windowFull:
				// The capture role decides about the limit before it
				// answers; this guards the count if it ever got it
				// wrong. The request is counted instead of stored.
				drops = append(drops, store.Drop{
					Reason: store.DropLimitReached, GroupID: r.GroupID, Count: 1, At: r.ReceivedAt,
				})
				ids[i] = 0
			case windowGone:
				ids[i] = 0
			default:
				ids[i] = id
			}
		}
		for _, d := range drops {
			if err := addDrop(ctx, tx, d); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Results of insertRequest that are not an ID.
const (
	windowGone int64 = -1 // the group was deleted after the request arrived
	windowFull int64 = -2 // the window has reached its limit
)

// insertRequest counts the request in its window and stores it. The window
// is counted first, so that a request never exceeds the limit, and closed
// when the request fills it.
func insertRequest(ctx context.Context, tx *sql.Tx, r *store.Request) (int64, error) {
	res, err := tx.ExecContext(ctx, `UPDATE capture_windows SET captured = captured + 1
		WHERE id = ? AND group_id = ? AND captured < capture_limit`, r.WindowID, r.GroupID)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		var one int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM capture_windows WHERE id = ? AND group_id = ?",
			r.WindowID, r.GroupID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return windowGone, nil
		}
		if err != nil {
			return 0, err
		}
		return windowFull, nil
	}
	at := micros(r.ReceivedAt)
	if _, err := tx.ExecContext(ctx, `UPDATE capture_windows SET stopped_at = ?, stop_reason = 'limit'
		WHERE id = ? AND stopped_at IS NULL AND captured >= capture_limit`, at, r.WindowID); err != nil {
		return 0, err
	}

	var parseError, status, tlsVersion, tlsCipher, serverName, alpn, fingerprint, ciphers, exts, sigs any
	var clientAddr, proxyHeader, proxyProblem, proxyProto, proxyHost any
	if r.ClientAddr != "" {
		clientAddr = r.ClientAddr
	}
	if p := r.Proxy; p != nil {
		proxyHeader, proxyProblem, proxyProto, proxyHost = p.Header, nullText(p.Problem), nullText(p.Proto), nullText(p.Host)
	}
	if r.ParseError != "" {
		parseError = r.ParseError
	}
	if r.ResponseStatus != 0 {
		status = r.ResponseStatus
	}
	if r.TLS != nil {
		tlsVersion, tlsCipher, serverName = int64(r.TLS.Version), int64(r.TLS.CipherSuite), nullBlob(r.TLS.ServerName)
		if r.ALPN != nil {
			alpn = encodeALPN(r.ALPN)
		}
		if r.Hello != nil {
			fingerprint = r.TLS.JA4
			ciphers = encodeCodes(r.Hello.CipherSuites)
			exts = encodeCodes(r.Hello.Extensions)
			sigs = encodeCodes(r.Hello.SignatureSchemes)
		}
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO requests
		(group_id, window_id, received_at, peer_addr, client_addr,
		 proxy_header, proxy_problem, proxy_proto, proxy_host,
		 proto, method, target, path, host, head, head_size,
		 body_size, body_size_exact, body_stored, trailing_size, parse_error, response_status,
		 tls_version, tls_cipher, tls_server_name, tls_alpn,
		 tls_ja4, tls_cipher_suites, tls_extensions, tls_signature_schemes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		r.GroupID, r.WindowID, at, r.PeerAddr, clientAddr, proxyHeader, proxyProblem, proxyProto, proxyHost,
		nullBlob(r.Proto), nullBlob(r.Method), nullBlob(r.Target), nullBlob(r.Path), nullBlob(r.Host),
		blob(r.Head), r.HeadSize, r.BodySize, r.BodySizeExact, len(r.Body), r.TrailingSize,
		parseError, status, tlsVersion, tlsCipher, serverName, alpn,
		fingerprint, ciphers, exts, sigs).Scan(&id); err != nil {
		return 0, err
	}
	if len(r.Body) > 0 || len(r.Trailing) > 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO request_bodies (request_id, body, trailing) VALUES (?, ?, ?)",
			id, blob(r.Body), blob(r.Trailing)); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// checkRequest rejects a request that the capture role cannot have built
// correctly. One wrong request fails the whole batch: that is a bug to find,
// not input to tolerate.
func checkRequest(r *store.Request) error {
	switch {
	case r.GroupID <= 0 || r.WindowID <= 0:
		return fmt.Errorf("%w: group and window are required", store.ErrInvalid)
	case r.ReceivedAt.IsZero():
		return fmt.Errorf("%w: time of arrival is required", store.ErrInvalid)
	case r.PeerAddr == "" || len(r.PeerAddr) > 128 || !store.ValidText(r.PeerAddr):
		return fmt.Errorf("%w: peer address must be text of 1 to 128 bytes", store.ErrInvalid)
	case r.ClientAddr != "" && !store.ValidClientAddr(r.ClientAddr):
		return fmt.Errorf("%w: client address must be an IP address as Skopos writes it", store.ErrInvalid)
	case r.Proxy != nil && r.Proxy.Check(r.ClientAddr) != nil:
		return r.Proxy.Check(r.ClientAddr)
	case r.HeadSize < int64(len(r.Head)):
		return fmt.Errorf("%w: head size is smaller than the stored head", store.ErrInvalid)
	case r.BodySize < int64(len(r.Body)):
		return fmt.Errorf("%w: body size is smaller than the stored body", store.ErrInvalid)
	case len(r.Trailing) > store.MaxTrailingBytes || r.TrailingSize < int64(len(r.Trailing)):
		return fmt.Errorf("%w: trailing bytes must fit their size and at most %d bytes", store.ErrInvalid, store.MaxTrailingBytes)
	case len(r.ParseError) > 64 || !store.ValidText(r.ParseError):
		return fmt.Errorf("%w: parse error code must be text of at most 64 bytes", store.ErrInvalid)
	case r.ResponseStatus != 0 && (r.ResponseStatus < 100 || r.ResponseStatus > 599):
		return fmt.Errorf("%w: response status %d", store.ErrInvalid, r.ResponseStatus)
	case r.TLS == nil && r.ALPN != nil:
		return fmt.Errorf("%w: application protocols need TLS", store.ErrInvalid)
	case r.TLS != nil && r.TLS.ServerName != nil && len(r.TLS.ServerName) == 0:
		return fmt.Errorf("%w: a server name must not be empty; nil means none", store.ErrInvalid)
	case r.ALPN != nil && !validALPN(r.ALPN):
		return fmt.Errorf("%w: application protocols must be 1 or more, each of 1 to 255 bytes", store.ErrInvalid)
	case r.TLS == nil && r.Hello != nil:
		return fmt.Errorf("%w: the lists of a ClientHello need TLS", store.ErrInvalid)
	case r.TLS != nil && (r.TLS.JA4 == "") != (r.Hello == nil):
		return fmt.Errorf("%w: a fingerprint needs the lists of its ClientHello, and the lists a fingerprint", store.ErrInvalid)
	case r.TLS != nil && r.TLS.JA4 != "" && !ja4.Valid(r.TLS.JA4):
		return fmt.Errorf("%w: the fingerprint is not in the form of JA4", store.ErrInvalid)
	case r.TLSBytes() > store.MaxTLSBytes:
		return fmt.Errorf("%w: what a request keeps of its ClientHello must not exceed %d bytes", store.ErrInvalid, store.MaxTLSBytes)
	}
	return nil
}

// encodeCodes writes 16-bit code points as two bytes each, in network order.
// An empty list is an empty BLOB, never NULL.
func encodeCodes(codes []uint16) []byte {
	b := make([]byte, 0, 2*len(codes))
	for _, c := range codes {
		b = binary.BigEndian.AppendUint16(b, c)
	}
	return b
}

// decodeCodes reads what encodeCodes wrote.
func decodeCodes(b []byte) ([]uint16, error) {
	if len(b)%2 != 0 {
		return nil, errors.New("stored code points are not a valid list")
	}
	codes := make([]uint16, len(b)/2)
	for i := range codes {
		codes[i] = binary.BigEndian.Uint16(b[2*i:])
	}
	return codes, nil
}

// validALPN reports whether protos can be stored as a protocol name list of
// a ClientHello: at least one protocol, each of 1 to 255 bytes.
func validALPN(protos [][]byte) bool {
	if len(protos) == 0 {
		return false
	}
	for _, p := range protos {
		if len(p) == 0 || len(p) > 255 {
			return false
		}
	}
	return true
}

// encodeALPN writes protocol names as in the ClientHello: each with one byte
// of length before it. The encoding keeps every name exact, whatever bytes
// it holds.
func encodeALPN(protos [][]byte) []byte {
	n := 0
	for _, p := range protos {
		n += 1 + len(p)
	}
	b := make([]byte, 0, n)
	for _, p := range protos {
		b = append(b, byte(len(p))) //nolint:gosec // G115: checkRequest bounds each name to 255 bytes
		b = append(b, p...)
	}
	return b
}

// decodeALPN reads what encodeALPN wrote. nil stays nil.
func decodeALPN(b []byte) ([][]byte, error) {
	if b == nil {
		return nil, nil
	}
	protos := [][]byte{}
	for len(b) > 0 {
		n := int(b[0])
		if n == 0 || 1+n > len(b) {
			return nil, errors.New("stored application protocols are not a valid list")
		}
		protos = append(protos, b[1:1+n:1+n])
		b = b[1+n:]
	}
	return protos, nil
}

func checkDrop(d store.Drop) error {
	switch d.Reason {
	case store.DropQueueFull, store.DropStorageFull, store.DropGroupStopped, store.DropLimitReached,
		store.DropNoGroup, store.DropConnectionLimit, store.DropMalformed, store.DropIncomplete,
		store.DropStoreError, store.DropTLSHandshake:
	default:
		return fmt.Errorf("%w: unknown reason %q", store.ErrInvalid, d.Reason)
	}
	required, allowed := d.Reason.Grouped()
	if required && d.GroupID == 0 {
		return fmt.Errorf("%w: %s needs a group", store.ErrInvalid, d.Reason)
	}
	if !allowed && d.GroupID != 0 {
		return fmt.Errorf("%w: %s cannot have a group", store.ErrInvalid, d.Reason)
	}
	if d.Count <= 0 || d.At.IsZero() || d.GroupID < 0 {
		return fmt.Errorf("%w: count, time and group must be set", store.ErrInvalid)
	}
	return nil
}

// addDrop adds to the count of a reason and group. Only the one writer
// changes counts, so an update followed by an insert cannot race.
func addDrop(ctx context.Context, tx *sql.Tx, d store.Drop) error {
	at := micros(d.At)
	if d.GroupID == 0 {
		res, err := tx.ExecContext(ctx, `UPDATE drop_counters SET count = count + ?, last_at = max(last_at, ?)
			WHERE reason = ? AND group_id IS NULL`, d.Count, at, string(d.Reason))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO drop_counters (reason, group_id, count, last_at)
			VALUES (?, NULL, ?, ?)`, string(d.Reason), d.Count, at)
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE drop_counters SET count = count + ?, last_at = max(last_at, ?)
		WHERE reason = ? AND group_id = ?`, d.Count, at, string(d.Reason), d.GroupID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	// A count of a group that was deleted in the meantime is discarded.
	_, err = tx.ExecContext(ctx, `INSERT INTO drop_counters (reason, group_id, count, last_at)
		SELECT ?, id, ?, ? FROM groups WHERE id = ?`, string(d.Reason), d.Count, at, d.GroupID)
	return err
}

// summaryColumns reads the values of a request whole; listColumns cuts
// them for lists. substr and length count bytes on a BLOB. Only long values
// go through substr, because substr turns an empty BLOB into NULL, which
// would make an empty value look unreadable. Both end with the version of
// the analysis and its codes as kind:code, separated by commas.
var (
	indexColumns = `coalesce((SELECT i.version FROM request_index i WHERE i.request_id = r.id), 0),
	(SELECT group_concat(c.kind || ':' || c.code, ',') FROM request_codes c WHERE c.request_id = r.id)`
	summaryColumns = `r.id, r.group_id, r.window_id, r.received_at, r.peer_addr,
	r.client_addr, r.proxy_header, r.proxy_problem, r.proxy_proto, r.proxy_host,
	r.proto, r.method, r.target, r.path, r.host, r.head_size, r.body_size, r.body_size_exact,
	r.body_stored, r.trailing_size, r.parse_error, r.response_status,
	r.tls_version, r.tls_cipher, r.tls_server_name, r.tls_ja4, 0, ` + indexColumns
	listColumns = fmt.Sprintf(`r.id, r.group_id, r.window_id, r.received_at, r.peer_addr,
	r.client_addr, r.proxy_header, r.proxy_problem, r.proxy_proto, r.proxy_host,
	%[2]s, %[3]s, %[4]s, %[5]s, %[6]s,
	r.head_size, r.body_size, r.body_size_exact, r.body_stored, r.trailing_size, r.parse_error, r.response_status,
	r.tls_version, r.tls_cipher, %[7]s, r.tls_ja4,
	max(coalesce(length(r.proto), 0), coalesce(length(r.method), 0), coalesce(length(r.target), 0),
	    coalesce(length(r.path), 0), coalesce(length(r.host), 0), coalesce(length(r.tls_server_name), 0)) > %[1]d, `+indexColumns,
		store.MaxListValueBytes, cut("r.proto"), cut("r.method"), cut("r.target"), cut("r.path"), cut("r.host"),
		cut("r.tls_server_name"))
)

// cut shortens a column to MaxListValueBytes; col is a constant of this
// package.
func cut(col string) string {
	return fmt.Sprintf("CASE WHEN length(%[1]s) > %[2]d THEN substr(%[1]s, 1, %[2]d) ELSE %[1]s END",
		col, store.MaxListValueBytes)
}

// Request returns a captured request with its raw bytes.
func (s *Store) Request(ctx context.Context, id int64) (store.Request, error) {
	var r store.Request
	var alpn, ciphers, exts, sigs []byte
	row := s.r.QueryRowContext(ctx, "SELECT "+summaryColumns+`, r.head, b.body, b.trailing, r.tls_alpn,
		r.tls_cipher_suites, r.tls_extensions, r.tls_signature_schemes
		FROM requests r LEFT JOIN request_bodies b ON b.request_id = r.id WHERE r.id = ?`, id)
	err := scanSummary(row, &r.RequestSummary, &r.Head, &r.Body, &r.Trailing, &alpn, &ciphers, &exts, &sigs)
	if errors.Is(err, sql.ErrNoRows) {
		return r, store.ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if r.ALPN, err = decodeALPN(alpn); err != nil {
		return r, err
	}
	if ciphers != nil {
		h := &store.ClientHello{}
		if h.CipherSuites, err = decodeCodes(ciphers); err != nil {
			return r, err
		}
		if h.Extensions, err = decodeCodes(exts); err != nil {
			return r, err
		}
		if h.SignatureSchemes, err = decodeCodes(sigs); err != nil {
			return r, err
		}
		r.Hello = h
	}
	if r.Body == nil {
		r.Body = []byte{}
	}
	if r.Trailing == nil {
		r.Trailing = []byte{}
	}
	return r, err
}

// listQuery builds the query of Requests. Every condition is a constant of
// this function; only the values are bound.
func listQuery(f *store.RequestFilter) (string, []any) {
	var (
		where []string
		args  []any
	)
	add := func(cond string, v any) {
		where = append(where, cond)
		args = append(args, v)
	}
	if f.GroupID != 0 {
		add("r.group_id = ?", f.GroupID)
	}
	if f.BeforeID != 0 {
		add("r.id < ?", f.BeforeID)
	}
	if f.AfterID != 0 {
		add("r.id > ?", f.AfterID)
	}
	if f.Search != "" {
		add("r.id IN (SELECT rowid FROM request_text WHERE request_text MATCH ?)", ftsPhrase(f.Search))
	}
	if f.Method != nil {
		add("r.method = ?", blob(f.Method))
	}
	if !f.Since.IsZero() {
		add("r.received_at >= ?", micros(f.Since))
	}
	if !f.Until.IsZero() {
		add("r.received_at < ?", micros(f.Until))
	}
	if f.MinBodySize != nil {
		add("r.body_size >= ?", *f.MinBodySize)
	}
	if f.MaxBodySize != nil {
		add("r.body_size <= ?", *f.MaxBodySize)
	}
	if f.Finding != "" {
		add("r.id IN (SELECT request_id FROM request_codes WHERE kind = 'finding' AND code = ?)", f.Finding)
	}
	if f.Anomaly != "" {
		add("r.id IN (SELECT request_id FROM request_codes WHERE kind = 'anomaly' AND code = ?)", f.Anomaly)
	}
	for _, set := range f.CodeSets {
		// One placeholder for each code; the codes are bound.
		var kinds []string
		for _, k := range []struct {
			kind  string
			codes []string
		}{{"finding", set.Findings}, {"anomaly", set.Anomalies}} {
			if len(k.codes) == 0 {
				continue
			}
			kinds = append(kinds, "(kind = '"+k.kind+"' AND code IN ("+strings.Repeat("?, ", len(k.codes)-1)+"?))")
			for _, c := range k.codes {
				args = append(args, c)
			}
		}
		where = append(where, "r.id IN (SELECT request_id FROM request_codes WHERE "+strings.Join(kinds, " OR ")+")")
	}
	if f.JA4 != "" {
		add("r.tls_ja4 = ?", f.JA4)
	}
	if f.Client != "" {
		add("r.client_addr = ?", f.Client)
	}
	q := "SELECT " + listColumns + " FROM requests r "
	if len(where) > 0 {
		q += "WHERE " + strings.Join(where, " AND ") + " "
	}
	return q + "ORDER BY r.id DESC LIMIT ?", append(args, f.Limit)
}

// ftsPhrase turns a term into an FTS5 string, so that the term is one phrase
// and none of its characters is read as an operator of the query syntax:
// inside double quotes, a double quote is written twice and every other
// character stands for itself. The trigram tokenizer then matches the
// phrase as a substring.
func ftsPhrase(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

// Requests lists captured requests, newest first.
func (s *Store) Requests(ctx context.Context, f store.RequestFilter) ([]store.RequestSummary, error) {
	if err := f.Check(); err != nil {
		return nil, err
	}
	q, args := listQuery(&f)
	rows, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	list := []store.RequestSummary{}
	for rows.Next() {
		var r store.RequestSummary
		if err := scanSummary(rows, &r); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func scanSummary(sc scanner, r *store.RequestSummary, extra ...any) error {
	var (
		received   int64
		parseError sql.NullString
		status     sql.NullInt64
		tlsVersion sql.NullInt64
		tlsCipher  sql.NullInt64
		serverName []byte
		ja4        sql.NullString
		codes      sql.NullString
		client     sql.NullString
		header     sql.NullString
		problem    sql.NullString
		proto      sql.NullString
		host       sql.NullString
	)
	dest := append([]any{
		&r.ID, &r.GroupID, &r.WindowID, &received, &r.PeerAddr, &client, &header, &problem, &proto, &host,
		&r.Proto, &r.Method, &r.Target, &r.Path, &r.Host, &r.HeadSize, &r.BodySize, &r.BodySizeExact,
		&r.BodyStored, &r.TrailingSize, &parseError, &status, &tlsVersion, &tlsCipher, &serverName, &ja4,
		&r.Shortened, &r.IndexVersion, &codes,
	}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return err
	}
	if tlsVersion.Valid {
		// The schema bounds both to 16 bits.
		r.TLS = &store.TLS{
			Version: uint16(tlsVersion.Int64), CipherSuite: uint16(tlsCipher.Int64), //nolint:gosec // G115: bounded by the schema
			ServerName: serverName, JA4: ja4.String,
		}
	}
	r.ClientAddr = client.String
	if header.Valid {
		r.Proxy = &store.Proxy{Header: header.String, Problem: problem.String, Proto: proto.String, Host: host.String}
	}
	r.ReceivedAt = fromMicros(received)
	r.ParseError = parseError.String
	r.ResponseStatus = int(status.Int64)
	r.Findings, r.Anomalies = splitCodes(codes.String)
	return nil
}

// splitCodes reads the codes of a request as group_concat joined them, in
// no particular order, and sorts them.
func splitCodes(joined string) (findings, anomalies []string) {
	findings, anomalies = []string{}, []string{}
	if joined == "" {
		return findings, anomalies
	}
	for _, kc := range strings.Split(joined, ",") {
		kind, code, _ := strings.Cut(kc, ":")
		if kind == "finding" {
			findings = append(findings, code)
		} else {
			anomalies = append(anomalies, code)
		}
	}
	slices.Sort(findings)
	slices.Sort(anomalies)
	return findings, anomalies
}

// Drops returns the counts of requests that were not recorded.
func (s *Store) Drops(ctx context.Context) ([]store.Drop, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT reason, coalesce(group_id, 0), count, last_at
		FROM drop_counters ORDER BY reason, group_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	drops := []store.Drop{}
	for rows.Next() {
		var (
			d      store.Drop
			reason string
			at     int64
		)
		if err := rows.Scan(&reason, &d.GroupID, &d.Count, &at); err != nil {
			return nil, err
		}
		d.Reason = store.DropReason(reason)
		d.At = fromMicros(at)
		drops = append(drops, d)
	}
	return drops, rows.Err()
}

// StoredBytes sums the captured bytes. length counts the bytes of a BLOB
// from the record header, without reading the value.
func (s *Store) StoredBytes(ctx context.Context) (int64, error) {
	var n int64
	err := s.r.QueryRowContext(ctx, `SELECT
		(SELECT coalesce(sum(length(head) + coalesce(length(tls_server_name), 0) + coalesce(length(tls_alpn), 0)
		    + coalesce(length(tls_ja4), 0) + coalesce(length(tls_cipher_suites), 0) + coalesce(length(tls_extensions), 0)
		    + coalesce(length(tls_signature_schemes), 0)), 0)
		 FROM requests) +
		(SELECT coalesce(sum(length(body) + length(trailing)), 0) FROM request_bodies)`).Scan(&n)
	return n, err
}
