// Package sdkv1 defines the public v1 invocation envelope, hook and event
// contract types shared by DS-Panel plugin host and plugins.
package sdkv1

import "time"

const (
	APIVersion    = "1.0.0"
	SchemaVersion = 1
)

type CallEnvelope struct {
	CallID   string    `json:"callId"`
	PluginID string    `json:"pluginId"`
	Version  string    `json:"version"`
	SiteID   string    `json:"siteId"`
	Deadline time.Time `json:"deadline"`
	Scope    string    `json:"scope"`
	Payload  any       `json:"payload,omitempty"`
}

type EventEnvelope struct {
	EventID       string    `json:"eventId"`
	Type          string    `json:"type"`
	SchemaVersion int       `json:"schemaVersion"`
	OccurredAt    time.Time `json:"occurredAt"`
	AggregateID   string    `json:"aggregateId"`
	Sequence      int64     `json:"sequence"`
	TraceID       string    `json:"traceId"`
	Data          any       `json:"data"`
}

type ValidationResult struct {
	Allow      bool   `json:"allow"`
	ReasonCode string `json:"reasonCode,omitempty"`
	Message    string `json:"message,omitempty"`
}

type DecorationTag struct {
	Label string `json:"label"`
	Icon  string `json:"icon,omitempty"`
	Note  string `json:"note,omitempty"`
}

type DecorationResult struct {
	Tags []DecorationTag `json:"tags,omitempty"`
}

type LifecycleResult struct {
	OK      bool           `json:"ok"`
	Error   string         `json:"error,omitempty"`
	Status  string         `json:"status,omitempty"`
	Message string         `json:"message,omitempty"`
	Values  map[string]any `json:"values,omitempty"`
}

// CatalogResult represents a complete snapshot. Costs use canonical cycles and
// decimal strings in the site's minor currency unit. Only -1 means unlimited.
type CatalogResult struct {
	Items []CatalogItem `json:"items"`
}
type CatalogRequest struct {
	AccountID string `json:"accountId"`
}
type CatalogItem struct {
	RemoteSKU     string            `json:"remoteSku"`
	Group         string            `json:"group"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	CPU           int               `json:"cpu"`
	MemoryMB      int               `json:"memoryMB"`
	DiskGB        int               `json:"diskGB"`
	BandwidthMbps int               `json:"bandwidthMbps"`
	IPCount       int               `json:"ipCount"`
	Region        string            `json:"region,omitempty"`
	Costs         map[string]string `json:"costs"`
	Stock         int               `json:"stock"`
	Available     bool              `json:"available"`
	Systems       []string          `json:"systems,omitempty"`
}
