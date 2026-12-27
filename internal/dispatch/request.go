package dispatch

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type Request struct {
	Vault     bool   `json:"vault,omitempty"`
	Inventory string `json:"inventory"`
	Group     string `json:"group"`
	Check     bool   `json:"check"`
	Files     []File `json:"files"`
	Timeout   int    `json:"timeout"`
}

// Session separates the one launch request from read-only reconnects.
// Old workers cannot mistake a session message for a regular Request.
type Session struct {
	ID     string   `json:"session"`
	Start  *Request `json:"start,omitempty"`
	Offset int64    `json:"offset,omitempty"`
}

type Frame struct {
	Interrupted bool   `json:"interrupted,omitempty"`
	ID          string `json:"session"`
	Offset      int64  `json:"offset"`
	Data        []byte `json:"data,omitempty"`
	Exit        *int   `json:"exit,omitempty"`
}
