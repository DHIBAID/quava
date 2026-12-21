package ssh

// ptyRequest is an SSH "pty-req" payload.
type ptyRequest struct {
	Term   string
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
	Modes  string
}
