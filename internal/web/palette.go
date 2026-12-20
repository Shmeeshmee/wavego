package web

import (
	"hash/fnv"
	"html/template"
)

// paletteFuncs gives templates the project colours as projectColor and palette.
var paletteFuncs = template.FuncMap{"projectColor": ProjectColor, "palette": Palette}

// projectColors are twelve colours that read on the dark page and are told apart from each other and from the
// status colours (done, running, waiting, failed). static/app.js holds the same table in the same order, and
// static/style.css the same values as --p0 to --p11; a test keeps the three equal.
var projectColors = [...]string{
	"#f472b6", // pink
	"#ff7f2a", // orange
	"#e9f56b", // citron
	"#a3e635", // lime
	"#b5e3a1", // sage
	"#2dd4bf", // teal
	"#22d3ee", // cyan
	"#8b7cf6", // iris
	"#c084fc", // purple
	"#e879f9", // fuchsia
	"#d6b88a", // tan
	"#fca5a5", // salmon
}

// ProjectColor is the colour of a project: a #rrggbb from the palette, stable for a name. It is the 32-bit
// FNV-1a hash of the name's UTF-8 bytes, mixed by mix32, modulo twelve, which wavego.color in static/app.js computes the same way,
// so a project has one colour on every page, in every chart and on every machine.
func ProjectColor(project string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(project))
	return projectColors[mix32(h.Sum32())%uint32(len(projectColors))]
}

// mix32 spreads the bits of a hash (the 32-bit finaliser of MurmurHash3), so names that differ only at the end
// still land on different colours.
func mix32(h uint32) uint32 {
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}

// Palette is the project colours, in order.
func Palette() []string { return append([]string(nil), projectColors[:]...) }
