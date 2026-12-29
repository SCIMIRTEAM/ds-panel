package upstream

import "slices"

// Registry resolves adapter implementations while enforcing environment gates.
type Registry struct {
	adapters map[string]Adapter
}

func NewRegistry() *Registry {
	return &Registry{adapters: map[string]Adapter{}}
}

func (r *Registry) Register(pluginID string, adapter Adapter) {
	if r.adapters == nil {
		r.adapters = map[string]Adapter{}
	}
	r.adapters[pluginID] = adapter
}

func (r *Registry) Resolve(pluginID, environment string) (Adapter, error) {
	if pluginID == "mock" && environment != "demo" {
		return nil, ErrForbiddenMock
	}
	if pluginID == "" || pluginID == "placeholder" {
		return nil, ErrNoAdapter
	}
	a, ok := r.adapters[pluginID]
	if !ok || a == nil {
		return nil, ErrNoAdapter
	}
	return a, nil
}

// SupportsRequired checks whether an adapter capability set is sufficient to
// publish a product offering the given billing cycles.
func (c CapabilitySet) SupportsRequired(cycles []string) bool {
	if !c.Provision || !c.Renew || !c.Terminate || !c.SyncStatus {
		return false
	}
	for _, cycle := range cycles {
		if !slices.Contains(c.Cycles, cycle) {
			return false
		}
	}
	return true
}
