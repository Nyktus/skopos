// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"context"
	"errors"
	"fmt"

	"github.com/Koebes26/skopos/internal/store"
)

// Service changes groups. It checks and normalizes settings before they
// reach the store and tells the capture role of every change, so that its
// snapshot follows the store. Reading goes to the store directly.
type Service struct {
	st      store.Store
	changed func(context.Context) error
}

// NewService returns a service on st. changed runs after every change that
// the store accepted, usually Router.Reload; nil means that no capture role
// runs in this process.
func NewService(st store.Store, changed func(context.Context) error) *Service {
	if changed == nil {
		changed = func(context.Context) error { return nil }
	}
	return &Service{st: st, changed: changed}
}

// ErrCaptureStale means that the store accepted a change, but the capture
// role in this process could not take it over. The change stays; capture
// works with the groups as they were until the next change succeeds.
var ErrCaptureStale = errors.New("group changed, but capture is not updated")

// notify runs after a change the store accepted. The change stays; the
// error says that the capture role does not know of it yet. The reload does
// not end with the caller's context: a client that goes away right after
// the change must not leave capture with the old groups.
func (s *Service) notify(ctx context.Context, err error) error {
	if err != nil {
		return err
	}
	if err := s.changed(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("%w: %w", ErrCaptureStale, err)
	}
	return nil
}

// Create checks spec and adds a stopped group.
func (s *Service) Create(ctx context.Context, spec store.GroupSpec) (store.Group, error) {
	spec, err := CheckSpec(spec)
	if err != nil {
		return store.Group{}, err
	}
	g, err := s.st.CreateGroup(ctx, spec)
	return g, s.notify(ctx, err)
}

// Update checks spec and changes a group. An open window keeps its limit.
func (s *Service) Update(ctx context.Context, id int64, spec store.GroupSpec) (store.Group, error) {
	spec, err := CheckSpec(spec)
	if err != nil {
		return store.Group{}, err
	}
	g, err := s.st.UpdateGroup(ctx, id, spec)
	return g, s.notify(ctx, err)
}

// Delete removes a group with its windows, requests and counts, and returns
// the number of requests it removed.
func (s *Service) Delete(ctx context.Context, id int64) (int64, error) {
	n, err := s.st.DeleteGroup(context.WithoutCancel(ctx), id)
	return n, s.deleted(ctx, n, err)
}

// Empty removes the requests of a group, which stays as it is, and returns
// their number.
func (s *Service) Empty(ctx context.Context, id int64) (int64, error) {
	n, err := s.st.EmptyGroup(context.WithoutCancel(ctx), id)
	return n, s.deleted(ctx, n, err)
}

// DeleteRequests removes captured requests and returns how many there were.
func (s *Service) DeleteRequests(ctx context.Context, ids []int64) (int64, error) {
	n, err := s.st.DeleteRequests(context.WithoutCancel(ctx), ids)
	return n, s.deleted(ctx, n, err)
}

// deleted is notify for a deletion, which the store does in steps: one that
// failed on the way has removed n requests, and capture and the views must
// learn of them. For the same reason a deletion does not end with the
// caller's context: an analyst who closes the tab ordered all of it.
func (s *Service) deleted(ctx context.Context, n int64, err error) error {
	if err != nil && n > 0 {
		return errors.Join(err, s.changed(context.WithoutCancel(ctx)))
	}
	return s.notify(ctx, err)
}

// Reorder puts the groups in the order of ids.
func (s *Service) Reorder(ctx context.Context, ids []int64) error {
	return s.notify(ctx, s.st.ReorderGroups(ctx, ids))
}

// Start opens a capture window with the full limit.
func (s *Service) Start(ctx context.Context, id int64) (store.Window, error) {
	w, err := s.st.StartGroup(ctx, id)
	return w, s.notify(ctx, err)
}

// Stop closes the open capture window of a group.
func (s *Service) Stop(ctx context.Context, id int64) error {
	return s.notify(ctx, s.st.StopGroup(ctx, id))
}

// StartAll starts every stopped group in one transaction.
func (s *Service) StartAll(ctx context.Context) error {
	return s.notify(ctx, s.st.StartAll(ctx))
}

// StopAll stops every running group in one transaction.
func (s *Service) StopAll(ctx context.Context) error {
	return s.notify(ctx, s.st.StopAll(ctx))
}
