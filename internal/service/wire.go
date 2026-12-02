package service

import "encoding/json"

// Job states.
const (
	StateUploading = "uploading"
	StateQueued    = "queued"
	StateRunning   = "running"
	StateDone      = "done"
	StateFailed    = "failed"
	StateExpired   = "expired"
)

// Failure reasons of a job.
const (
	ReasonExit           = "exit"
	ReasonSignal         = "signal"
	ReasonTimeout        = "timeout"
	ReasonCancelled      = "cancelled"
	ReasonStart          = "start"
	ReasonNoOutput       = "no_output"
	ReasonOutputTooLarge = "output_too_large"
	ReasonUploadTimeout  = "upload_timeout"
	ReasonNodeStopped    = "node_stopped"
)

// ChunkBytes is the most raw bytes one service.put carries or one service.result returns.
const ChunkBytes = 524288

// MaxWaitS is the longest long poll of service.result.
const MaxWaitS = 30

// SubmitParams are the params of service.submit.
type SubmitParams struct {
	Interface string          `json:"interface"`
	Type      string          `json:"type"`
	Size      int64           `json:"size"`
	Out       string          `json:"out,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Data      []byte          `json:"data,omitempty"`
}

// SubmitResult answers service.submit.
type SubmitResult struct {
	Job      string `json:"job"`
	State    string `json:"state"`
	Received int64  `json:"received"`
}

// PutParams are the params of service.put.
type PutParams struct {
	Job    string `json:"job"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
}

// PutResult answers service.put.
type PutResult struct {
	State    string `json:"state"`
	Received int64  `json:"received"`
}

// ResultParams are the params of service.result.
type ResultParams struct {
	Job    string `json:"job"`
	WaitS  int    `json:"wait_s"`
	After  string `json:"after"`
	Offset int64  `json:"offset"`
}

// ResultAnswer answers service.result. Data and Type come only with state done.
type ResultAnswer struct {
	Job       string `json:"job"`
	Interface string `json:"interface"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Type      string `json:"type,omitempty"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	Data      []byte `json:"data,omitempty"`
	EOF       bool   `json:"eof"`
}

// CancelParams are the params of service.cancel.
type CancelParams struct {
	Job string `json:"job"`
}

// CancelResult answers service.cancel.
type CancelResult struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}
