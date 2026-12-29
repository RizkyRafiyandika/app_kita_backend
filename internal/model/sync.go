package model

import "time"

type SyncRequest struct {
	HorizonUntil          time.Time      `json:"horizon_until"`
	Items                 []SharedItem   `json:"items"`
	Occurrences           []Occurrence   `json:"occurrences"`
	ControlVisits         []ControlVisit `json:"control_visits,omitempty"`
	ActiveItemIDs         *[]string      `json:"active_item_ids"`
	ActiveControlVisitIDs *[]string      `json:"active_control_visit_ids,omitempty"`
}

type SyncResponse struct {
	Accepted int      `json:"accepted"`
	Rejected []string `json:"rejected"`
}
