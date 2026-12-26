package progress

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func fullReport() Report {
	d := sample()
	d.Series = append(d.Series[:0:0],
		Series{Name: SeriesCost, Unit: "usd"}, Series{Name: SeriesDone, Unit: "count"}, Series{Name: SeriesNotDone, Unit: "count"},
		Series{Name: SeriesPlans, Unit: "usd"})
	for i := range 8 {
		l := day(d.From.AddDate(0, 0, i))
		d.Series[0].Points = append(d.Series[0].Points, Point{l, float64(i*i%7) * 2.3})
		d.Series[1].Points = append(d.Series[1].Points, Point{l, float64(i * 5 % 9)})
		d.Series[2].Points = append(d.Series[2].Points, Point{l, float64(i % 3)})
	}
	for i := range 11 {
		d.Series[3].Points = append(d.Series[3].Points, Point{fmt.Sprintf("Plan %c with a title of some length", 'A'+i), 20 / float64(i+1)})
	}
	return Report{ID: "20261223-180000", Data: d, Story: &Story{Moved: []string{"The export now retries."}, Next: []string{"Pull request #27 is next."}, Left: 2}}
}

func TestPage(t *testing.T) {
	r := fullReport()
	p := string(Page(r))
	if dir := os.Getenv("WAVEGO_REPORT_SAMPLE"); dir != "" { // to look at one: WAVEGO_REPORT_SAMPLE=<folder> go test -run TestPage
		if err := os.WriteFile(filepath.Join(dir, "report.html"), []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"$45.53", "$30.00 before (&#43;52%)", "The export now retries.", "2 sentences were left out", "Nothing.",
		"3 plans more cost", "5 of 7", "#27", "Waits on you", `max-width: 1100px`, "@media print", `role="img" aria-label="Cost per day: `} {
		if !strings.Contains(p, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if n := strings.Count(p, "<svg"); n != 3 {
		t.Errorf("%d charts, want 3", n)
	}
	for _, bad := range []string{"http:", "https:", "//", "<script", "<link", "<img", "url(", "@import", "NaN", "Inf", "ZgotmplZ"} {
		if strings.Contains(p, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	for _, svg := range regexp.MustCompile(`(?s)<svg.*?</svg>`).FindAllString(p, -1) {
		for dec := xml.NewDecoder(strings.NewReader(svg)); ; {
			if _, err := dec.Token(); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Errorf("a chart is not well formed: %v", err)
				break
			}
		}
	}
}

func TestPageStoryStates(t *testing.T) {
	r := fullReport()
	r.Story = nil
	if p := string(Page(r)); !strings.Contains(p, "still being written") {
		t.Error("a report without a story does not say that it is being written")
	}
	if s := Settled(r, r.Data.Made.Add(time.Minute)).Story; s != nil {
		t.Errorf("the story was given up after a minute: %+v", s)
	}
	r = Settled(r, r.Data.Made.Add(time.Hour))
	if p := string(Page(r)); !strings.Contains(p, "There is no story: its session ended") || strings.Contains(p, "still being written") {
		t.Error("the story of an hour ago is not given up")
	}
	off := StoryOff()
	r.Story = &off
	if p := string(Page(r)); !strings.Contains(p, "There is no story: the story is turned off.") {
		t.Error("the page does not say why there is no story")
	}
}

func TestHostileTextStaysText(t *testing.T) {
	const evil = `</title></svg><script>alert(1)</script><img src=x onerror="alert(2)">`
	r := fullReport()
	r.Data.Project = evil
	r.Data.Plans[0].Title, r.Data.Plans[0].Run, r.Data.Plans[0].Status = evil, evil, evil
	r.Data.Series[0].Points[1].Label, r.Data.Series[3].Points[0].Label = evil, evil
	r.Data.Running, r.Data.Waiting, r.Data.Merged = []string{evil}, []string{evil}, []string{evil}
	r.Data.Facts[0].Label, r.Data.Facts[0].Text = evil, evil
	r.Story.Moved, r.Story.Missing = []string{evil}, ""
	p := string(Page(r))
	r.Story.Missing = evil
	p += string(Page(r))
	if strings.Contains(p, "<script") || strings.Contains(p, "<img") || strings.Contains(p, `onerror="`) {
		t.Error("a title became markup")
	}
}

func TestStore(t *testing.T) {
	s := Store{Home: t.TempDir()}
	r := fullReport()
	r.Story = nil
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var ids []string
	for i := range KeepReports + 1 {
		r.ID = s.NewID("example-app", at.Add(time.Duration(i/2)*time.Second)) // two at each second: the ids differ
		ids = append(ids, r.ID)
		if err := s.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.List("example-app")
	if err != nil || len(l) != KeepReports || l[0].ID != ids[KeepReports] || l[KeepReports-1].ID != ids[1] {
		t.Fatalf("%d reports kept, %v", len(l), err)
	}
	if _, err := s.Load("example-app", ids[0]); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the oldest report is still there: %v", err)
	}
	if _, err := os.Stat(s.HTML("example-app", ids[0])); !os.IsNotExist(err) {
		t.Errorf("the oldest page is still there: %v", err)
	}
	r.Story = &Story{Moved: []string{"The export now retries."}}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("example-app", r.ID)
	if err != nil || got.Story == nil || got.Story.Moved[0] != r.Story.Moved[0] || got.Data.Plans[0] != r.Data.Plans[0] || !got.Data.Made.Equal(r.Data.Made) {
		t.Fatalf("read back %+v, %v", got, err)
	}
	if b, err := os.ReadFile(s.HTML("example-app", r.ID)); err != nil || !strings.Contains(string(b), "The export now retries.") {
		t.Errorf("the page has no story: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir("example-app"), "20270101-000000.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := r
	other.Data.Project = "other-app"
	if err := s.Save(other); err != nil {
		t.Fatal(err)
	}
	if l, err := s.List(""); err != nil || len(l) != KeepReports+1 {
		t.Errorf("%d reports of all projects, %v", len(l), err)
	}
}

func TestStoreRefusesNames(t *testing.T) {
	s := Store{Home: t.TempDir()}
	for _, c := range [][2]string{{"..", "20261201-090000"}, {"a/b", "20261201-090000"}, {"", "20261201-090000"}, {"example-app", "../x"}, {"example-app", ""}} {
		if _, err := s.Load(c[0], c[1]); !errors.Is(err, ErrName) {
			t.Errorf("Load(%q, %q): %v", c[0], c[1], err)
		}
		r := Report{ID: c[1]}
		r.Data.Project = c[0]
		if err := s.Save(r); !errors.Is(err, ErrName) {
			t.Errorf("Save(%q, %q): %v", c[0], c[1], err)
		}
	}
	if l, err := s.List("example-app"); err != nil || len(l) != 0 {
		t.Errorf("a project without reports: %v, %v", l, err)
	}
}
