// Package wavego holds the skill for chat apps, embedded into the binary so that wavego setup can install it.
package wavego

import _ "embed"

// Skill is the bytes of SKILL.md.
//
//go:embed SKILL.md
var Skill []byte
