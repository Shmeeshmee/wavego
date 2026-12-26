package web

import (
	"context"
	"time"
)

// The Docker calls of v2.34 on the containers panel's fake: the panel asks for none of them.
func (d *fakeDocker) Up(context.Context, string, []string, time.Duration) error {
	d.note("up")
	return nil
}
func (d *fakeDocker) StopServices(string, string) error  { d.note("stop services"); return nil }
func (d *fakeDocker) ServicesBytes(string, string) int64 { return 0 }
