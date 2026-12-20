package mcp

import (
	"context"
	"fmt"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/syncmain"
)

// wave_sync (v2.14 SPEC S1): bring a repository's main folder up to its remote's branch.

// SyncIn is the input of wave_sync.
type SyncIn struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// syncGit runs the git of wave_sync; tests replace it.
var syncGit core.Runner = core.ExecRunner{}

// sync refuses a repository that is not allowed, then syncs its main folder with syncmain.Sync.
func (s *server) sync(ctx context.Context, in SyncIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	g, err := gitx.OpenWith(repo, syncGit)
	if err != nil {
		return "", fmt.Errorf("wave_sync: %w", err)
	}
	res, err := syncmain.Sync(ctx, g, syncGit, s.d.Store, syncmain.Options{Branch: in.Branch})
	if err != nil {
		return "", fmt.Errorf("wave_sync: %w", err)
	}
	return res.Text(), nil
}
