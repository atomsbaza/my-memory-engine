package cli

// ignoreTTYInput has nothing to do on Windows, which has no job-control stop.
func ignoreTTYInput() {}
