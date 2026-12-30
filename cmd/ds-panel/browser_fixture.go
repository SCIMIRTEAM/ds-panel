//go:build ds_panel_browser_fixture

package main

import (
	"ds-panel/internal/domains"
	"ds-panel/internal/domains/acmetest"
)

// Only Playwright builds use the loopback ACME directory and test DNS zone.
func init() {
	newDomainManager = func(cfg domains.Config) *domains.Manager {
		ca, err := acmetest.NewServer()
		if err != nil {
			panic(err)
		}
		return acmetest.InstallManager(cfg, ca)
	}
}
