// Package app wires the collector, the MySQL monitor and the frame model
// into a sampling loop shared by the TUI and batch mode.
package app

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/bylee5/dbiotop/internal/limits"
	"github.com/bylee5/dbiotop/internal/model"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
	"github.com/bylee5/dbiotop/internal/sampler"
)

// Loop samples on an interval and publishes frames.
type Loop struct {
	Collector *sampler.Collector
	Limits    *limits.Set
	MySQL     *mysqlmon.Monitor // nil when disabled

	interval atomic.Int64
	paused   atomic.Bool
	refresh  chan struct{}
	frames   chan *model.Frame
}

// NewLoop returns a loop with the given interval.
func NewLoop(c *sampler.Collector, lim *limits.Set, my *mysqlmon.Monitor, interval time.Duration) *Loop {
	l := &Loop{Collector: c, Limits: lim, MySQL: my, refresh: make(chan struct{}, 1), frames: make(chan *model.Frame, 1)}
	l.interval.Store(int64(interval))
	return l
}

// Frames delivers the newest frame; stale ones are dropped.
func (l *Loop) Frames() <-chan *model.Frame { return l.frames }

// Interval returns the sampling interval.
func (l *Loop) Interval() time.Duration { return time.Duration(l.interval.Load()) }

// SetInterval changes the interval from the next cycle on.
func (l *Loop) SetInterval(d time.Duration) {
	if d < 200*time.Millisecond {
		d = 200 * time.Millisecond
	}
	l.interval.Store(int64(d))
	l.RefreshNow()
}

// SetPaused stops or resumes sampling.
func (l *Loop) SetPaused(p bool) { l.paused.Store(p) }

// RefreshNow samples immediately.
func (l *Loop) RefreshNow() {
	select {
	case l.refresh <- struct{}{}:
	default:
	}
}

func (l *Loop) mysqlFrame() *mysqlmon.Frame {
	if l.MySQL == nil {
		return &mysqlmon.Frame{Enabled: false, CkptPct: -1}
	}
	return l.MySQL.Latest()
}

// Run samples until ctx is done.
func (l *Loop) Run(ctx context.Context) {
	if l.MySQL != nil {
		go l.MySQL.Run(ctx, l.Interval)
	}
	prev := l.Collector.Collect()
	l.publish(model.Compute(nil, prev, l.Limits, l.mysqlFrame()))
	timer := time.NewTimer(l.Interval())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-l.refresh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		timer.Reset(l.Interval())
		if l.paused.Load() {
			prev = nil
			continue
		}
		cur := l.Collector.Collect()
		if prev == nil {
			// Just resumed: start a fresh baseline rather than averaging
			// over the pause.
			prev = cur
			continue
		}
		l.publish(model.Compute(prev, cur, l.Limits, l.mysqlFrame()))
		prev = cur
	}
}

func (l *Loop) publish(f *model.Frame) {
	for {
		select {
		case l.frames <- f:
			return
		default:
			select {
			case <-l.frames:
			default:
			}
		}
	}
}
