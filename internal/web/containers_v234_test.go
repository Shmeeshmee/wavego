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

// The Docker calls of v2.35 on the fake: nothing here asks for shared services.
func (d *fakeDocker) ComposeConfig(string) ([]byte, error) { return nil, nil }
func (d *fakeDocker) ComposeVersion() (string, error)      { return "", nil }
func (d *fakeDocker) UpProject(context.Context, string, string, string, []string, time.Duration) error {
	return nil
}
func (d *fakeDocker) Port(string, string, int) (int, error) { return 0, nil }
func (d *fakeDocker) RemoveProject(string) error            { return nil }
