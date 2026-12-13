package spltest

// Checkers: each CheckPn reads the ground-truth log and reports the first
// violation of property Pn.

import (
	"fmt"
	"time"

	"p3/spl"
)

const (
	applySkew      = 50 * time.Millisecond // max gap between members applying one command (P2)
	convergeWindow = 2 * time.Second       // how long a SYNCED member may lag a version (P4)
	positionSkew   = 50 * time.Millisecond // max gap between two members' positions (P1)
	catchUp        = 2 * time.Second       // P1 grace after a rejoin or a late update
	sampleFresh    = 20 * time.Millisecond // P1 only compares samples taken this close together
	clockSlack     = 2 * time.Millisecond  // P3 group clocks run up to 5% apart while slewing, over a sampleFresh gap
)

// version is a state's (Epoch, Seq), usable as a map key.
type version [2]uint64

func versionOf(st spl.PlaybackState) version { return version{st.Epoch, st.Seq} }

// Each check returns nil if the property held for the whole log, or an
// error describing the first violation.

// CheckP1 checks that SYNCED, playing members stay within 50 ms of each other.
// A member counts once it has been SYNCED for catchUp (2 s grace after a
// rejoin) and, if it got its current version late, held it for catchUp
// (grace after a late update). Only members on the same version are
// compared; a member stuck on an old one is P4's job. Samples within
// applySkew of a version's scheduled time are skipped. Samples of different
// members are taken a moment apart, so the earlier one is moved forward by
// the time between them before comparing.
func CheckP1(l *Log) error {
	type member struct {
		last        Event         // latest sample
		syncedSince time.Duration // when it last became SYNCED; -1 while not SYNCED
		lateUntil   time.Duration // exempt until then after getting a version late
		switchAt    time.Duration // true time its current version is scheduled for
	}
	// around a version's scheduled time one member may have jumped and another
	// not yet; how far apart they may jump is P2's job
	switching := func(m *member, now time.Duration) bool {
		d := now - m.switchAt
		return d > -applySkew && d < applySkew
	}
	members := map[string]*member{}
	counts := func(m *member, now time.Duration) bool {
		return m.syncedSince >= 0 && now-m.syncedSince >= catchUp &&
			now >= m.lateUntil && m.last.State.Playing && !switching(m, now)
	}

	for _, e := range l.Events() {
		if e.Kind == CRASH {
			delete(members, e.Member)
		}
		if e.Kind != SAMPLE {
			continue
		}
		m := members[e.Member]
		if m == nil {
			m = &member{syncedSince: -1}
			members[e.Member] = m
		}
		switch {
		case e.Status != spl.SYNCED:
			m.syncedSince = -1
		case m.syncedSince < 0:
			m.syncedSince = e.True
		}
		// first sample of a new version, already past its scheduled time: late
		newVersion := m.last.Member == "" || versionOf(m.last.State) != versionOf(e.State)
		if newVersion && e.GroupTime > e.State.AnchorTime {
			m.lateUntil = e.True + catchUp
		}
		if newVersion {
			m.switchAt = e.True + e.State.AnchorTime - e.GroupTime
		}
		m.last = e

		if !counts(m, e.True) {
			continue
		}
		for id, o := range members {
			if id == e.Member || !counts(o, e.True) || versionOf(o.last.State) != versionOf(e.State) {
				continue
			}
			gap := e.True - o.last.True
			if gap > sampleFresh {
				continue // o's latest sample is too old to compare
			}
			then := o.last.PlayerPos + time.Duration(float64(gap)*o.last.State.Rate)
			diff := e.PlayerPos - then
			if diff > positionSkew || diff < -positionSkew {
				return fmt.Errorf("P1: at %v %s is at %v but %s is at %v (%v apart, max %v)",
					e.True, e.Member, e.PlayerPos, id, then, diff, positionSkew)
			}
		}
	}
	return nil
}

// CheckP2 checks that members apply each command within 50 ms of each other.
// A member applies a version when it makes its first player call tagged with
// it. Only members that were SYNCED when the group first applied the version
// count; one that was cut off is expected to apply it late when it rejoins.
func CheckP2(l *Log) error {
	status := map[string]spl.Status{}                 // each member's latest sampled status
	applied := map[version]map[string]time.Duration{} // version -> member -> first call time
	eligible := map[version]map[string]bool{}         // version -> members SYNCED at first call
	var order []version                               // versions in the order first applied

	for _, e := range l.Events() {
		if e.Kind == SAMPLE {
			status[e.Member] = e.Status
			continue
		}
		if e.Kind == CRASH {
			delete(status, e.Member)
			continue
		}
		v := versionOf(e.State)
		if applied[v] == nil {
			applied[v] = map[string]time.Duration{}
			eligible[v] = map[string]bool{}
			for m, st := range status {
				eligible[v][m] = st == spl.SYNCED
			}
			order = append(order, v)
		}
		if _, ok := applied[v][e.Member]; !ok {
			applied[v][e.Member] = e.True
		}
	}

	for _, v := range order {
		var first, last time.Duration
		var firstM, lastM string
		for m, at := range applied[v] {
			if !eligible[v][m] {
				continue
			}
			if firstM == "" || at < first {
				first, firstM = at, m
			}
			if lastM == "" || at > last {
				last, lastM = at, m
			}
		}
		if last-first > applySkew {
			return fmt.Errorf("P2: version %d.%d applied by %s at %v but by %s at %v (%v apart, max %v)",
				v[0], v[1], firstM, first, lastM, last, last-first, applySkew)
		}
	}
	return nil
}

// CheckP3 checks that no member's real clock error exceeds its reported bound.
// There is no true group time to compare against (it is an average of the
// members' clocks), so it checks pairs: if each member is within its bound of
// group time, two members' group clocks differ by at most the sum of their
// bounds. A clock's error is its GroupTime minus true time; samples of
// different members are compared only when taken within sampleFresh, with
// clockSlack for how far their clocks can run apart in between.
func CheckP3(l *Log) error {
	last := map[string]Event{} // latest sample of each member
	for _, e := range l.Events() {
		if e.Kind == CRASH {
			delete(last, e.Member)
		}
		if e.Kind != SAMPLE {
			continue
		}
		last[e.Member] = e
		for id, o := range last {
			if id == e.Member || e.True-o.True > sampleFresh {
				continue
			}
			gap := (e.GroupTime - e.True) - (o.GroupTime - o.True)
			if gap < 0 {
				gap = -gap
			}
			if max := e.Uncertainty + o.Uncertainty + clockSlack; gap > max {
				return fmt.Errorf("P3: at %v %s's group clock is %v from %s's, but their bounds are %v and %v (max %v)",
					e.True, e.Member, gap, id, e.Uncertainty, o.Uncertainty, max)
			}
		}
	}
	return nil
}

// CheckP4 checks that connected members converge on one state within 2 seconds.
// "Connected" means SYNCED: a member that has been SYNCED for convergeWindow
// must hold every version that has existed anywhere for convergeWindow.
func CheckP4(l *Log) error {
	type seen struct {
		st spl.PlaybackState
		at time.Duration
	}
	var order []seen                          // versions in the order they first appeared
	known := map[version]bool{}               // versions already in order
	syncedSince := map[string]time.Duration{} // when each member last became SYNCED
	var due spl.PlaybackState                 // newest version at least convergeWindow old
	next := 0                                 // first entry of order not yet folded into due

	for _, e := range l.Events() {
		if e.Kind == CRASH {
			delete(syncedSince, e.Member)
			continue
		}
		if k := versionOf(e.State); !known[k] {
			known[k] = true
			order = append(order, seen{e.State, e.True})
		}
		for next < len(order) && order[next].at+convergeWindow <= e.True {
			if spl.Newer(order[next].st, due) {
				due = order[next].st
			}
			next++
		}
		if e.Kind != SAMPLE {
			continue
		}
		if e.Status != spl.SYNCED {
			delete(syncedSince, e.Member)
			continue
		}
		since, ok := syncedSince[e.Member]
		if !ok {
			syncedSince[e.Member] = e.True
			continue
		}
		if e.True-since >= convergeWindow && spl.Newer(due, e.State) {
			return fmt.Errorf("P4: at %v %s is SYNCED at version %d.%d, but %d.%d has existed for over %v",
				e.True, e.Member, e.State.Epoch, e.State.Seq, due.Epoch, due.Seq, convergeWindow)
		}
	}
	return nil
}

// CheckP5 checks that no member ever moves to an older state version.
// A crash loses the state by design, so a restarted member starts over.
// It reads SAMPLE events only. A player call reads its version after taking
// its timestamp, so in time order it can look newer than a later sample.
func CheckP5(l *Log) error {
	last := map[string]spl.PlaybackState{} // newest version each member has shown
	for _, e := range l.Events() {
		if e.Kind == CRASH {
			delete(last, e.Member)
		}
		if e.Kind != SAMPLE {
			continue
		}
		prev, ok := last[e.Member]
		if ok && spl.Newer(prev, e.State) {
			return fmt.Errorf("P5: at %v %s went from version %d.%d back to %d.%d",
				e.True, e.Member, prev.Epoch, prev.Seq, e.State.Epoch, e.State.Seq)
		}
		last[e.Member] = e.State
	}
	return nil
}
