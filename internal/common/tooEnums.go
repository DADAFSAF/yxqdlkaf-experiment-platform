package common

// Tool identifies a supported runtime, service, executable or Python distribution.
// The zero value and arbitrary strings are unsupported. Provider IDs are separate.
type Tool string

const (
	ToolPython    Tool = "python"
	ToolK6        Tool = "k6"
	ToolMitmdump  Tool = "mitmdump"
	ToolMitmproxy Tool = "mitmproxy"
	ToolDuckDB    Tool = "duckdb"
	ToolFaker     Tool = "faker"
	ToolPandas    Tool = "pandas"
	ToolNumPy     Tool = "numpy"
	ToolToxiproxy Tool = "toxiproxy"
	ToolHTTPTask  Tool = "http-task"
)

// ToolKind determines which local checks apply. Unknown tools fail closed.
type ToolKind uint8

const (
	UnsupportedTool ToolKind = iota
	PreinstalledRuntime
	ExternalService
	NativeExecutable
	PythonPackage
)

// Kind classifies exact registration keys only. Never infer a tool from a path,
// a command, a provider's display name or an import error.
func (t Tool) Kind() ToolKind {
	switch t {
	case ToolPython:
		return PreinstalledRuntime
	case ToolHTTPTask, ToolToxiproxy:
		return ExternalService
	case ToolK6, ToolMitmdump:
		return NativeExecutable
	case ToolDuckDB, ToolMitmproxy, ToolFaker, ToolPandas, ToolNumPy:
		return PythonPackage
	default:
		return UnsupportedTool
	}
}
