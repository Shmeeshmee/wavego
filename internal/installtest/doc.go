// Package installtest tests the release files: `make release` (the archives, SHA256SUMS and the copy of
// install.sh), install.sh against a local server, and the release workflow. Its tests are in the full set:
// they build wavego twice and skip under -short.
package installtest
