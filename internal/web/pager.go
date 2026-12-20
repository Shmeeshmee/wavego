package web

import (
	"net/http"
	"slices"
	"strconv"
)

// The pager of a table (v2.4 SPEC §3): the page sizes a reader picks, "1–25 of 37" and the page links, which
// the pager template (templates/pager.html) renders under a table whose Pager NewPager built, and
// static/pager.js applies the size the browser remembers for the table. Every paged table is built with
// NewPager (v2.5 removed the pager of the earlier versions).

// PageSizes are the page sizes a reader may choose.
var PageSizes = []int{10, 25, 50, 100}

// Pager is one page of a table: rows From to To (To excluded) of Total, page Page of Pages, Per rows a page.
// Table is the table's key, used in the parameters per_<table> and page_<table>; "" for a page with one
// table, whose parameters are per and page. Link is the address of a page at a size, the request's other
// parameters kept.
type Pager struct {
	Table string                     `json:"table"`
	Per   int                        `json:"size"`
	Sizes []int                      `json:"sizes"`
	Page  int                        `json:"page"`
	Pages int                        `json:"pages"`
	From  int                        `json:"from"`
	To    int                        `json:"to"`
	Total int                        `json:"total"`
	Link  func(page, per int) string `json:"-"`

	// Param is the address parameter that picks the page; Prev and Next are the addresses of the pages
	// before and after ("" when there is none).
	Param string `json:"param"`
	Prev  string `json:"prev,omitempty"`
	Next  string `json:"next,omitempty"`
}

// NewPager is the pager of a table of total rows on the page the request asks for: per_<table> and
// page_<table> (per and page when table is ""). A size not in PageSizes, or not a number, is defaultPer; a
// page not a number or below 1 is the first, one past the end the last.
func NewPager(r *http.Request, table string, defaultPer, total int) Pager {
	perKey, pageKey := "per", "page"
	if table != "" {
		perKey, pageKey = "per_"+table, "page_"+table
	}
	q := r.URL.Query()
	per := defaultPer
	if n, err := strconv.Atoi(q.Get(perKey)); err == nil && slices.Contains(PageSizes, n) {
		per = n
	}
	page := 1
	if n, err := strconv.Atoi(q.Get(pageKey)); err == nil && n > 1 {
		page = n
	}
	link := func(page, per int) string {
		v := r.URL.Query()
		if page <= 1 {
			v.Del(pageKey)
		} else {
			v.Set(pageKey, strconv.Itoa(page))
		}
		if per == defaultPer {
			v.Del(perKey)
		} else {
			v.Set(perKey, strconv.Itoa(per))
		}
		if len(v) == 0 {
			return "?"
		}
		return "?" + v.Encode()
	}
	p := pageAt(page, per, total)
	p.Table, p.Param, p.Link = table, pageKey, link
	p.links()
	return p
}

// PerParam is the address parameter of the table's page size: per_<table>, or per for a page with one table.
func (p Pager) PerParam() string {
	if p.Table == "" {
		return "per"
	}
	return "per_" + p.Table
}

// Shown tells whether the table has a pager at all: not when every row fits the smallest size.
func (p Pager) Shown() bool {
	return len(p.Sizes) > 0 && p.Total > p.Sizes[0]
}

// pagerLink is one link of the pager: a size or a page; Current marks the one shown, and a link with no
// Href and no Current is a gap between page numbers.
type pagerLink struct {
	Text    string
	Href    string
	Current bool
}

// SizeLinks are the links to each page size, back on the first page; the current size is marked.
func (p Pager) SizeLinks() []pagerLink {
	var l []pagerLink
	for _, n := range p.Sizes {
		l = append(l, pagerLink{Text: strconv.Itoa(n), Href: p.Link(1, n), Current: n == p.Per})
	}
	return l
}

// PageLinks are the links to the pages at the current size: every page when there are seven or fewer, else
// the first, the last and the ones beside the current, with a gap ("…") where pages are left out. None for
// a table of one page.
func (p Pager) PageLinks() []pagerLink {
	if p.Pages <= 1 {
		return nil
	}
	var l []pagerLink
	last := 0
	for n := 1; n <= p.Pages; n++ {
		if p.Pages > 7 && n != 1 && n != p.Pages && (n < p.Page-1 || n > p.Page+1) {
			continue
		}
		if last > 0 && n > last+1 {
			l = append(l, pagerLink{Text: "…"})
		}
		l = append(l, pagerLink{Text: strconv.Itoa(n), Href: p.Link(n, p.Per), Current: n == p.Page})
		last = n
	}
	return l
}

// pageAt is page page (from 1; past the end, the last) of total rows, per a page.
func pageAt(page, per, total int) Pager {
	per = max(per, 1)
	p := Pager{Per: per, Sizes: PageSizes, Total: total, Pages: max(1, (total+per-1)/per)}
	p.Page = min(max(page, 1), p.Pages)
	p.From = (p.Page - 1) * per
	p.To = min(p.From+per, total)
	return p
}

// links sets Prev and Next from Link.
func (p *Pager) links() {
	if p.Page > 1 {
		p.Prev = p.Link(p.Page-1, p.Per)
	}
	if p.Page < p.Pages {
		p.Next = p.Link(p.Page+1, p.Per)
	}
}
