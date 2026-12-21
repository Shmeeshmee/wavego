package forge

import (
	"errors"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// errViewedStub is what the stubs below give until the gh calls behind them are built.
var errViewedStub = errors.New("gh: marking pull request files viewed is not built yet")

// PRFiles lists the files of a pull request. A stub for now: it gives an error.
func (g *gh) PRFiles(number int) ([]core.PRFile, error) { return nil, errViewedStub }

// MarkViewed marks files of a pull request viewed. A stub for now: it marks none and gives an error.
func (g *gh) MarkViewed(number int, paths []string) (int, error) { return 0, errViewedStub }
