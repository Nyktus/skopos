// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"slices"
	"strings"

	"github.com/Koebes26/skopos/internal/store"
)

// A tag is a name for a fixed set of codes of findings and anomalies: a
// request carries the tag when it has at least one of them. Skopos assigns
// tags on its own; nobody creates, renames or changes them. Each code
// belongs to one tag at most. The tags are derived from the stored codes
// whenever a request is read, so that a change here needs no new analysis,
// and the store knows nothing of them: a filter by tags is a condition on
// sets of codes.
//
// The order is the order of the tags in the web UI: markers of attacks
// first, then the protocol, then the data. The web UI holds the names and
// colors of the tags; a test keeps the IDs of both in step.
type tag struct {
	ID        string
	Findings  []string
	Anomalies []string
}

var tags = []tag{
	{ID: "injection", Findings: []string{"sql_injection", "xss", "template_injection", "shell_injection", "crlf_injection", "log4shell"}},
	{ID: "path_probe", Findings: []string{"path_traversal", "probe_path"}},
	{ID: "scanner", Findings: []string{"scanner_user_agent", "oast_domain"}},
	{ID: "hidden_text", Findings: []string{"tag_characters", "bidi_control", "zero_width"}},
	{ID: "header_spoofing", Findings: []string{"override_header", "forwarding_untrusted"}},
	{ID: "credentials", Findings: []string{"jwt", "jwt_alg_none", "basic_auth"}},
	{ID: "weak_tls", Findings: []string{"tls_old_version", "tls_weak_cipher"}},
	{ID: "smuggling", Anomalies: []string{
		"duplicate_content_length", "duplicate_transfer_encoding", "content_length_with_transfer_encoding",
		"transfer_encoding_ignored", "chunk_extension", "chunked_trailer_fields", "chunked_malformed", "duplicate_host",
		"trailing_bytes",
	}},
	{ID: "malformed", Anomalies: []string{
		"bare_lf", "obs_fold", "field_without_colon", "space_before_colon", "leading_empty_lines", "request_rejected",
	}},
	{ID: "compression", Findings: []string{"compression_ratio"}, Anomalies: []string{"content_encoding_malformed", "content_encoding_unsupported"}},
	{ID: "obfuscated", Findings: []string{"percent_encoding"}},
	{ID: "encoded", Findings: []string{"base64", "hex", "hash", "high_entropy"}},
	{ID: "incomplete", Findings: []string{"analysis_partial", "analysis_failed"}, Anomalies: []string{"head_incomplete", "fields_dropped", "body_truncated"}},
}

// tagsOf returns the IDs of the tags of a request with these codes, in the
// order of the table.
func tagsOf(findings, anomalies []string) []string {
	out := []string{}
	for _, t := range tags {
		if slices.ContainsFunc(t.Findings, func(c string) bool { return slices.Contains(findings, c) }) ||
			slices.ContainsFunc(t.Anomalies, func(c string) bool { return slices.Contains(anomalies, c) }) {
			out = append(out, t.ID)
		}
	}
	return out
}

// tagIDs lists the IDs for the sentence of an error.
func tagIDs() string {
	ids := make([]string, len(tags))
	for i, t := range tags {
		ids[i] = t.ID
	}
	return strings.Join(ids, ", ")
}

// codeSetsOf reads the value of the parameter tag: one or more IDs,
// separated by commas, each once. It returns the sets of codes that a
// request must all match, or false.
func codeSetsOf(v string) ([]store.CodeSet, bool) {
	var sets []store.CodeSet
	var seen []string
	for id := range strings.SplitSeq(v, ",") {
		i := slices.IndexFunc(tags, func(t tag) bool { return t.ID == id })
		if i < 0 || slices.Contains(seen, id) {
			return nil, false
		}
		seen = append(seen, id)
		sets = append(sets, store.CodeSet{Findings: tags[i].Findings, Anomalies: tags[i].Anomalies})
	}
	return sets, true
}
