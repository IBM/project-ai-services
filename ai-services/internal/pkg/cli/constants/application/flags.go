package application

// CreateFlags contains all flag names for the 'application create' command.
type CreateFlags struct {
	Template   string
	Params     string
	Model      string
	WorkerName string
}

// Create holds the flag constants for the 'application create' command.
var Create = CreateFlags{
	Template:   "template",
	Params:     "params",
	Model:      "model",
	WorkerName: "worker",
}

// DeleteFlags contains all flag names for the 'application delete' command.
type DeleteFlags struct {
	// Common flags - valid for all runtimes
	SkipCleanup string
	AutoYes     string

	// OpenShift-specific flags
	Timeout string
}

// Delete holds the flag constants for the 'application delete' command.
var Delete = DeleteFlags{
	// Common flags
	SkipCleanup: "skip-cleanup",
	AutoYes:     "yes",

	// OpenShift-specific flags
	Timeout: "timeout",
}

// LogsFlags contains all flag names for the 'application logs' command.
type LogsFlags struct {
	// Common flags - valid for all runtimes
	Pod       string
	Container string
}

// Logs holds the flag constants for the 'application logs' command.
var Logs = LogsFlags{
	Pod:       "pod",
	Container: "container",
}

// PsFlags contains all flag names for the 'application ps' command.
type PsFlags struct {
	// Common flags - valid for all runtimes
	Output string
}

// Ps holds the flag constants for the 'application ps' command.
var Ps = PsFlags{
	Output: "output",
}

// Made with Bob
