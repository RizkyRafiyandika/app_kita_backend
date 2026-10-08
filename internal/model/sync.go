package model

import "time"

// SyncRequest adalah batch dari HP Patient (§14.9). Sengaja tanpa device_id -- itu diambil dari
// token yang sudah login (lihat sync_handler.go), bukan dipercaya dari body.
type SyncRequest struct {
	HorizonUntil time.Time    `json:"horizon_until"`
	Items        []SharedItem `json:"items"`
	Occurrences  []Occurrence `json:"occurrences"`
}

type SyncResponse struct {
	Accepted int      `json:"accepted"`
	Rejected []string `json:"rejected"`
}
