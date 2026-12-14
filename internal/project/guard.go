package project

import "errors"

// ErrInsideRunner is returned when a command that changes a project runs
// inside a runner. Projects change only from the main session, where the
// user sees and approves what happens.
var ErrInsideRunner = errors.New("runners cannot change projects; ask the main session")
