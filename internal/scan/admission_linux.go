package scan

import (
	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
)

const linkReservation = 96

// admission is the sole writer of a scan's index and hard-link table. It
// receives metadata by value and never owns a filesystem descriptor.
type admission struct {
	session *Session
	owners  analysis.Owners
	live    *Live
}

func newAdmission(session *Session, live *Live) admission {
	return admission{session: session, owners: make(analysis.Owners), live: live}
}

func (a *admission) accept(parent store.ID, name string, metadata linuxfs.Metadata) (store.ID, error) {
	if a.live != nil {
		a.live.begin()
		defer a.live.end()
	}
	index := a.session.Index
	id, err := index.Append(parent, name, metadata.Kind, metadata.Own)
	if err != nil || metadata.Kind == analysis.Directory || parent == 0 || metadata.Links <= 1 {
		return id, err
	}
	if _, ok := a.owners[metadata.Identity]; !ok && !index.Reserve(linkReservation) {
		// The walk stops here, so no subsequent alias can be charged.
		index.MarkPartial(id)
		return id, store.ErrLimit
	}
	if alias := a.owners.Attribute(metadata.Identity, id, index.PathLess); alias != 0 {
		index.Uncharge(alias)
	}
	return id, nil
}

func (a *admission) placeholder(parent store.ID, name string, issue store.Issue) error {
	a.live.begin()
	defer a.live.end()
	id, err := a.session.Index.AppendPlaceholder(parent, name, analysis.Sizes{Missing: analysis.MissingApparent | analysis.MissingAllocated})
	if err != nil {
		return err
	}
	a.issue(id, issue)
	return nil
}

func (a *admission) report(id store.ID, issue store.Issue) {
	a.live.begin()
	defer a.live.end()
	a.issue(id, issue)
}

func (a *admission) issue(id store.ID, issue store.Issue) {
	a.session.Index.Report(id, issue)
	if issue == store.SkippedMount {
		a.session.SkippedMounts++
	} else {
		a.session.Issues++
	}
}

func (a *admission) markPartial(id store.ID) {
	a.live.begin()
	a.session.Index.MarkPartial(id)
	a.live.end()
}

func (a *admission) finalize() {
	a.live.begin()
	a.session.Index.Finalize()
	a.live.end()
}
