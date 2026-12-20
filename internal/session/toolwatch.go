package session

// ToolWatch is told by the stream reader when a tool starts and ends, so that the idle watcher does not count
// a tool in progress as silence (v2.1). id is the tool_use id; summary is a short form of its input, such
// as the command of a Bash call.
type ToolWatch interface {
	Started(id, name, summary string)
	Ended(id string)
}
