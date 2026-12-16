//go:build linux

package filesystem

type fileResult struct {
	Content    string `json:"content"`
	Truncated  bool   `json:"truncated"`
	StartLine  *int   `json:"start_line,omitempty"`
	EndLine    *int   `json:"end_line,omitempty"`
	TotalLines *int   `json:"total_lines,omitempty"`
}

type editResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	BytesWritten int    `json:"bytes_written"`
}

type multiEditResult struct {
	Files             []editResult `json:"files"`
	TotalEdits        int          `json:"total_edits"`
	TotalReplacements int          `json:"total_replacements"`
}

type deleteResult struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

type moveResult struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Kind        string `json:"kind"`
	Overwritten bool   `json:"overwritten"`
}

type directoryEntry struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

type directoryResult struct {
	Entries   []directoryEntry `json:"entries"`
	Truncated bool             `json:"truncated"`
}

type grepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type grepResult struct {
	Matches         []grepMatch `json:"matches"`
	Truncated       bool        `json:"truncated"`
	TruncatedReason string      `json:"truncated_reason,omitempty"`
}

type findResult struct {
	Files           []directoryEntry `json:"files"`
	Truncated       bool             `json:"truncated"`
	TruncatedReason string           `json:"truncated_reason,omitempty"`
}
