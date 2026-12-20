// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"slices"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/search"
	"github.com/Koebes26/skopos/internal/store"
)

// anomalyVersion changes whenever the anomalies of a stored request can
// change, through anomaliesOf or the parser.
const anomalyVersion = 2

// IndexVersion is the version of what IndexEntryOf derives. It changes with
// the analysis, the anomalies and the text of the search, so that a change
// of any of them indexes stored requests again.
const IndexVersion = analysis.Version*10000 + anomalyVersion*100 + search.Version

// IndexEntryOf derives what the list filters and searches by: the codes of
// the findings and anomalies that the detail of the request shows, and the
// text that package search finds terms in.
func IndexEntryOf(req store.Request) store.IndexEntry {
	p := partsOf(req)
	// Not bounded by the API: the pass after writing takes one request at a
	// time.
	p.decompress()
	e := store.IndexEntry{RequestID: req.ID, Findings: []string{}, Anomalies: []string{}}
	for _, a := range anomaliesOf(p) {
		e.Anomalies = append(e.Anomalies, a.Code)
	}
	// The codes of every finding, also of those beyond the limit of the
	// report, so that no filter misses a marker a sender buried.
	e.Findings = codesOf(append(e.Findings, p.analyze().Codes...))
	e.Anomalies = codesOf(e.Anomalies)

	e.HeadText = search.Text(req.Head)
	e.BodyText = search.Text(search.BodyPart(req.Body))
	if p.chunked != nil {
		e.DecodedText = search.Text(search.BodyPart(p.chunked.Data))
	}
	if d := p.decompressed; d != nil {
		e.DecompressedText = search.Text(search.DecompressedPart(d.Data, len(req.Body)))
	}
	return e
}

// codesOf sorts codes, keeps each once and at most store.MaxCodes of them.
// There are fewer codes than that; the bound only keeps a future code from
// failing the whole entry.
func codesOf(codes []string) []string {
	slices.Sort(codes)
	codes = slices.Compact(codes)
	return codes[:min(len(codes), store.MaxCodes)]
}
