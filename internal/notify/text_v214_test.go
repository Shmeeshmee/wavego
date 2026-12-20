package notify

import (
	"context"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestTitleTextAndBodyText: set, they are the title and the text as they are; unset, Title and Text are
// made from the fields as before.
func TestTitleTextAndBodyText(t *testing.T) {
	m := msg
	m.TitleText, m.BodyText = "wavego · example-app · billing", "GitHub billing is blocking CI on example/app."
	if got := Title(m); got != m.TitleText {
		t.Errorf("title %q", got)
	}
	if got := Text(m); got != m.BodyText {
		t.Errorf("text %q", got)
	}
	if Title(msg) != "wavego · example-app · feat/demo · finished" || Text(msg) == "" {
		t.Errorf("without them: %q / %q", Title(msg), Text(msg))
	}

	fakeWorld(t, true, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	r := &core.FakeRunner{}
	if res := Send(context.Background(), config.Notify{Desktop: true}, r, m); len(res) != 1 || !res[0].OK {
		t.Fatalf("results %+v", res)
	}
	a := r.Calls()[0].Args
	i := indexOf(a, "notify-send")
	if i < 0 || len(a) != i+4 || a[i+2] != m.TitleText || a[i+3] != m.BodyText {
		t.Fatalf("args %q", a)
	}
}
