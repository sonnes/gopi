// Package acphook holds the process start of the ACP driver of
// pkg/agent/acp. The tests of the acp package and of each wrapper of it,
// such as pkg/agent/agy, replace [Start] to replay a trace. A wrapper
// cannot reach an unexported name of acp, and acp exports no hook for a
// test.
package acphook

import "github.com/sonnes/gopi/pkg/agent/internal/cliproc"

// Start starts the command of an ACP agent. Tests replace it.
var Start = cliproc.Start
