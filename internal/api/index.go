// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"slices"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/search"
	"github.com/Koebes26/skopos/internal/store"
)

// anomalyVersion changes whenever the anomalies of a stored request can
// change, through anomaliesOf or the parser.
const anomalyVersion = 1

// IndexVersion is the version of what IndexEntryOf derives. It changes with
// the analysis, the anomalies and the text of the search, so that a change
// of any of them indexes stored requests again.
const IndexVersion = analysis.Version*10000 + anomalyVersion*100 + search.Version

// IndexEntryOf derives what the list filters and searches by: the codes of
// the findings and anomalies that the detail of the request shows, and the
// text that package search finds terms in.
func IndexEntryOf(req store.Request) store.IndexEntry {
	h := rawhttp.ParseHead(req.Head)
	var chunked *rawhttp.Chunked
	if framingOf(&h) == framingChunked {
		c := rawhttp.DecodeChunked(req.Body)
		chunked = &c
	}
	e := store.IndexEntry{RequestID: req.ID, Findings: []string{}, Anomalies: []string{}}
	for _, a := range anomaliesOf(req, &h, chunked) {
		e.Anomalies = append(e.Anomalies, a.Code)
	}
	in := analysis.Input{Head: req.Head, Parsed: &h, Body: req.Body, BodyIn: analysis.InBody}
	if chunked != nil {
		in.Body, in.BodyIn = chunked.Data, analysis.InBodyDecoded
	}
	// The codes of every finding, also of those beyond the limit of the
	// report, so that no filter misses a marker a sender buried.
	e.Findings = codesOf(append(e.Findings, analysis.Analyze(in).Codes...))
	e.Anomalies = codesOf(e.Anomalies)

	e.HeadText = search.Text(req.Head)
	e.BodyText = search.Text(searchedPart(req.Body))
	if chunked != nil {
		e.DecodedText = search.Text(searchedPart(chunked.Data))
	}
	return e
}

// searchedPart is the part of a body that the search covers.
func searchedPart(b []byte) []byte {
	return b[:min(len(b), search.IndexedBodyBytes)]
}

// codesOf sorts codes, keeps each once and at most store.MaxCodes of them.
// There are fewer codes than that; the bound only keeps a future code from
// failing the whole entry.
func codesOf(codes []string) []string {
	slices.Sort(codes)
	codes = slices.Compact(codes)
	return codes[:min(len(codes), store.MaxCodes)]
}
