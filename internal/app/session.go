// Package app owns interactive scanning and navigation without terminal dependencies.
package app

import (
	"context"
	"errors"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

type Status string

const (
	Idle       Status = "Ready"
	Scanning   Status = "Scanning"
	Cancelling Status = "Cancelling"
	Complete   Status = "Complete"
	Partial    Status = "Partial"
	Cancelled  Status = "Cancelled"
	Failed     Status = "Failed"
)

type Scope uint8

const (
	Automatic Scope = iota
	Directory
	File
	ScopeCount
)

func (s Scope) String() string {
	return [...]string{"Automatic", "Directory tree", "Regular file"}[s]
}

type Target struct {
	Path  string
	Scope Scope
}

type Job struct {
	Generation uint64
	Target     Target
	ctx        context.Context
	cancel     context.CancelFunc
	live       *scan.Live
	source     *listingSource
}

type listingSource struct{ marker byte }

type Finished struct {
	Generation uint64
	Status     Status
	Err        error
}

func (j *Job) Run() Finished {
	session, err := j.live.Run(j.ctx, j.Target.Path)
	out := Finished{Generation: j.Generation, Status: Complete, Err: err}
	root, ok := session.Index.Entry(store.Root)
	switch {
	case errors.Is(err, context.Canceled):
		out.Status = Cancelled
	case !ok:
		out.Status = Failed
	case err != nil || root.Partial:
		out.Status = Partial
	}
	return out
}

type Session struct {
	Job    *Job
	Status Status
	Err    error

	parent  context.Context
	options scan.Options
	next    uint64
	queued  *Target
}

func NewSession(parent context.Context, options scan.Options) Session {
	return Session{parent: parent, options: options, Status: Idle}
}

func (s *Session) Running() bool { return s.Status == Scanning || s.Status == Cancelling }

// Start replaces completed sessions. A running scan is cancelled and its
// replacement waits for it to release the filesystem and index.
func (s *Session) Start(target Target) *Job {
	if s.Running() {
		s.Cancel()
		s.queued = &target
		return nil
	}
	s.next++
	ctx, cancel := context.WithCancel(s.parent)
	var kind analysis.Kind
	switch target.Scope {
	case Directory:
		kind = analysis.Directory
	case File:
		kind = analysis.File
	}
	options := s.options
	options.RootKind = kind
	s.Job = &Job{
		Generation: s.next,
		Target:     target,
		ctx:        ctx,
		cancel:     cancel,
		live:       scan.NewLive(options),
		source:     new(listingSource),
	}
	s.Status, s.Err = Scanning, nil
	return s.Job
}

func (s *Session) Cancel() {
	s.queued = nil
	if s.Running() {
		s.Status = Cancelling
		s.Job.cancel()
	}
}

func (s *Session) Finish(result Finished) *Job {
	if s.Job == nil || result.Generation != s.Job.Generation || !s.Running() {
		return nil
	}
	s.Job.cancel()
	s.Status, s.Err = result.Status, result.Err
	if s.queued != nil {
		target := *s.queued
		s.queued = nil
		return s.Start(target)
	}
	return nil
}
